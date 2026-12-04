package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// APIError is the error representation shared by the local HTTP resources.
type APIError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

type auditOperationRecord struct {
	digest   [32]byte
	done     chan struct{}
	response AuditChangeApplyResponse
	status   int
	err      error
}

// operationSubmission selects either a reviewed plan or an audit remediation batch.
type operationSubmission struct {
	AuditChangeApplyRequest
	PlanID string `json:"plan_id,omitempty"`
}

type operationService struct {
	mu             sync.Mutex
	byKey          map[string]*auditOperationRecord
	byID           map[string]*auditOperationRecord
	plans          map[string]storedOperationPlan
	gate           chan struct{}
	execute        AuditChangeExecutor
	authorizeAudit func(context.Context, []string) error
	now            func() time.Time
}

func newOperationService(execute AuditChangeExecutor, authorizeAudit func(context.Context, []string) error, now func() time.Time) *operationService {
	return &operationService{
		byKey:          make(map[string]*auditOperationRecord),
		byID:           make(map[string]*auditOperationRecord),
		plans:          make(map[string]storedOperationPlan),
		gate:           make(chan struct{}, 1),
		execute:        execute,
		authorizeAudit: authorizeAudit,
		now:            now,
	}
}

func (service *operationService) apply(ctx context.Context, key string, request operationSubmission) (AuditChangeApplyResponse, int, error) {
	encoded, err := json.Marshal(request)
	if err != nil {
		return AuditChangeApplyResponse{}, http.StatusUnprocessableEntity, err
	}
	digest := sha256.Sum256(encoded)
	service.mu.Lock()
	if existing, ok := service.byKey[key]; ok {
		service.mu.Unlock()
		if existing.digest != digest {
			return AuditChangeApplyResponse{}, http.StatusConflict, errors.New("idempotency key already identifies a different operation")
		}
		select {
		case <-existing.done:
		case <-ctx.Done():
			select {
			case <-existing.done:
			default:
				return AuditChangeApplyResponse{}, http.StatusRequestTimeout, ctx.Err()
			}
		}
		return existing.response, existing.status, existing.err
	}
	record := &auditOperationRecord{digest: digest, done: make(chan struct{})}
	service.byKey[key] = record
	service.mu.Unlock()

	response, status, err := service.executeSerialized(ctx, request)
	service.mu.Lock()
	if err != nil {
		delete(service.byKey, key)
	} else {
		response.OperationID = rand.Text()
		service.byID[response.OperationID] = record
	}
	record.response, record.status, record.err = response, status, err
	close(record.done)
	service.mu.Unlock()
	return response, status, err
}

func (service *operationService) executeSerialized(ctx context.Context, request operationSubmission) (AuditChangeApplyResponse, int, error) {
	select {
	case service.gate <- struct{}{}:
		defer func() { <-service.gate }()
	case <-ctx.Done():
		return service.canceledOperation(request, ctx.Err())
	}
	if err := ctx.Err(); err != nil {
		return service.canceledOperation(request, err)
	}

	var response AuditChangeApplyResponse
	if request.PlanID != "" {
		plan, status, err := service.submitPlan(request.PlanID)
		if err != nil {
			return AuditChangeApplyResponse{}, status, err
		}
		response = runOperationPlan(ctx, plan)
	} else {
		validationError := validateAuditChangePaths(ctx, request.AuditChangeApplyRequest)
		if err := ctx.Err(); err != nil {
			return service.canceledOperation(request, err)
		}
		if validationError != nil {
			return AuditChangeApplyResponse{}, http.StatusUnprocessableEntity, validationError
		}
		if service.authorizeAudit != nil {
			paths := make([]string, len(request.Changes))
			for index, change := range request.Changes {
				paths[index] = change.Path
			}
			if err := service.authorizeAudit(ctx, paths); err != nil {
				if ctx.Err() != nil {
					return service.canceledOperation(request, ctx.Err())
				}
				return AuditChangeApplyResponse{}, checkoutErrorStatus(err), err
			}
		}
		response = service.execute(ctx, request.AuditChangeApplyRequest)
	}
	status := completedOperationStatus(ctx, &response)
	return response, status, nil
}

func completedOperationStatus(ctx context.Context, response *AuditChangeApplyResponse) int {
	if ctx.Err() != nil {
		response.Status = "canceled"
		return http.StatusRequestTimeout
	}
	if response.Error != "" {
		response.Status = "failed"
		return http.StatusInternalServerError
	}
	for _, result := range response.Results {
		if result.Status == "failed" {
			response.Status = "failed"
			return http.StatusConflict
		}
	}
	response.Status = "succeeded"
	return http.StatusCreated
}

func (service *operationService) canceledOperation(request operationSubmission, err error) (AuditChangeApplyResponse, int, error) {
	response := AuditChangeApplyResponse{Status: "canceled"}
	if request.PlanID != "" {
		plan, ok := service.readPlan(request.PlanID)
		if !ok {
			return AuditChangeApplyResponse{}, http.StatusNotFound, errOperationPlanMissing
		}
		for index, target := range plan.Targets {
			result := plannedTargetResult(plan, index, target)
			result.Status, result.Error = "skipped", err.Error()
			response.Results = append(response.Results, result)
		}
		return response, http.StatusRequestTimeout, nil
	}
	for _, change := range request.Changes {
		response.Results = append(response.Results, AuditChangeApplyResult{
			ID: change.ID, Kind: change.Kind, Path: change.Path, Status: "skipped", Error: err.Error(),
		})
	}
	return response, http.StatusRequestTimeout, nil
}

func (service *operationService) read(id string) (AuditChangeApplyResponse, bool) {
	service.mu.Lock()
	defer service.mu.Unlock()
	record, exists := service.byID[id]
	if !exists {
		return AuditChangeApplyResponse{}, false
	}
	return record.response, true
}

func (service *operationService) storePlan(kind AuditChangeKind, targets []OperationPlanTarget) operationPlan {
	plan := operationPlan{ID: rand.Text(), Kind: kind, Targets: append([]OperationPlanTarget{}, targets...)}
	service.mu.Lock()
	defer service.mu.Unlock()
	now := service.now()
	var oldestID string
	var oldest time.Time
	for id, stored := range service.plans {
		if now.Sub(stored.createdAt) >= planLifetime {
			delete(service.plans, id)
			continue
		}
		if oldestID == "" || stored.createdAt.Before(oldest) {
			oldestID, oldest = id, stored.createdAt
		}
	}
	if len(service.plans) >= maximumOperationPlans {
		delete(service.plans, oldestID)
	}
	service.plans[plan.ID] = storedOperationPlan{plan: plan, createdAt: now}
	return plan
}

func (service *operationService) readPlan(id string) (operationPlan, bool) {
	service.mu.Lock()
	defer service.mu.Unlock()
	stored, exists := service.plans[id]
	return stored.plan, exists && service.now().Sub(stored.createdAt) < planLifetime
}

func (service *operationService) submitPlan(id string) (operationPlan, int, error) {
	service.mu.Lock()
	defer service.mu.Unlock()
	stored, exists := service.plans[id]
	if !exists || service.now().Sub(stored.createdAt) >= planLifetime {
		return operationPlan{}, http.StatusNotFound, errOperationPlanMissing
	}
	if stored.submitted {
		return operationPlan{}, http.StatusConflict, errors.New("this plan was already submitted")
	}
	for _, target := range stored.plan.Targets {
		if target.Status == OperationPlanReady {
			stored.submitted = true
			service.plans[id] = stored
			return stored.plan, http.StatusCreated, nil
		}
	}
	return operationPlan{}, http.StatusUnprocessableEntity, errors.New("this plan has no changes to apply")
}

func plannedTargetResult(plan operationPlan, index int, target OperationPlanTarget) AuditChangeApplyResult {
	return AuditChangeApplyResult{ID: fmt.Sprintf("%s-%d", plan.ID, index+1), Kind: plan.Kind, Path: target.Path}
}

func runOperationPlan(ctx context.Context, plan operationPlan) AuditChangeApplyResponse {
	results := make([]AuditChangeApplyResult, 0, len(plan.Targets))
	for index, target := range plan.Targets {
		result := plannedTargetResult(plan, index, target)
		switch {
		case ctx.Err() != nil:
			result.Status, result.Error = "skipped", ctx.Err().Error()
		case target.Status != OperationPlanReady:
			result.Status, result.Message = "skipped", target.Message
		default:
			if err := target.Apply(ctx); err != nil {
				result.Status, result.Error = "failed", err.Error()
			} else {
				result.Status, result.Message = "succeeded", "Origin protocol changed."
			}
		}
		results = append(results, result)
	}
	return AuditChangeApplyResponse{Results: results}
}
