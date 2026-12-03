package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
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
}

type auditOperationService struct {
	mu      sync.Mutex
	byKey   map[string]*auditOperationRecord
	byID    map[string]*auditOperationRecord
	gate    chan struct{}
	execute AuditChangeExecutor
}

func newAuditOperationService(execute AuditChangeExecutor) *auditOperationService {
	return &auditOperationService{
		byKey:   make(map[string]*auditOperationRecord),
		byID:    make(map[string]*auditOperationRecord),
		gate:    make(chan struct{}, 1),
		execute: execute,
	}
}

func (service *auditOperationService) apply(ctx context.Context, key string, request AuditChangeApplyRequest) (AuditChangeApplyResponse, int, error) {
	encoded, err := json.Marshal(request)
	if err != nil {
		return AuditChangeApplyResponse{}, http.StatusUnprocessableEntity, err
	}
	digest := sha256.Sum256(encoded)
	service.mu.Lock()
	if existing, ok := service.byKey[key]; ok {
		service.mu.Unlock()
		if existing.digest != digest {
			return AuditChangeApplyResponse{}, http.StatusConflict, fmt.Errorf("idempotency key already identifies a different operation")
		}
		select {
		case <-existing.done:
			return existing.response, existing.status, nil
		case <-ctx.Done():
			return AuditChangeApplyResponse{}, http.StatusRequestTimeout, ctx.Err()
		}
	}
	id := rand.Text()
	record := &auditOperationRecord{
		digest: digest, done: make(chan struct{}),
		response: AuditChangeApplyResponse{OperationID: id, Status: "running"},
	}
	service.byKey[key], service.byID[id] = record, record
	service.mu.Unlock()

	response, status := service.executeSerialized(ctx, request)
	response.OperationID = id
	service.mu.Lock()
	record.response, record.status = response, status
	close(record.done)
	service.mu.Unlock()
	return response, status, nil
}

func (service *auditOperationService) executeSerialized(ctx context.Context, request AuditChangeApplyRequest) (AuditChangeApplyResponse, int) {
	if ctx.Err() != nil {
		return canceledAuditOperation(request, ctx.Err()), http.StatusRequestTimeout
	}
	select {
	case service.gate <- struct{}{}:
		defer func() { <-service.gate }()
	case <-ctx.Done():
		return canceledAuditOperation(request, ctx.Err()), http.StatusRequestTimeout
	}
	if ctx.Err() != nil {
		return canceledAuditOperation(request, ctx.Err()), http.StatusRequestTimeout
	}

	response := service.execute(ctx, request)
	status := http.StatusCreated
	response.Status = "succeeded"
	if response.Error != "" {
		response.Status, status = "failed", http.StatusInternalServerError
	}
	for _, result := range response.Results {
		if result.Status == "failed" {
			response.Status, status = "failed", http.StatusConflict
		}
	}
	if ctx.Err() != nil {
		response.Status, status = "canceled", http.StatusRequestTimeout
	}
	return response, status
}

func canceledAuditOperation(request AuditChangeApplyRequest, err error) AuditChangeApplyResponse {
	response := AuditChangeApplyResponse{Status: "canceled"}
	for _, change := range request.Changes {
		response.Results = append(response.Results, AuditChangeApplyResult{
			ID: change.ID, Kind: change.Kind, Path: change.Path, Status: "skipped", Error: err.Error(),
		})
	}
	return response
}

func (service *auditOperationService) read(id string) (AuditChangeApplyResponse, bool) {
	service.mu.Lock()
	defer service.mu.Unlock()
	record, exists := service.byID[id]
	if !exists {
		return AuditChangeApplyResponse{}, false
	}
	return record.response, true
}
