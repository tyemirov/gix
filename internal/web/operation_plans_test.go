package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRepositoryOperationPlanFreezesTargetsAndReplaysPartialResult(t *testing.T) {
	root := t.TempDir()
	first, second := filepath.Join(root, "first"), filepath.Join(root, "second")
	var applied []string
	options := testServerOptions()
	options.PlanOperation = func(_ context.Context, request OperationPlanRequest) ([]OperationPlanTarget, error) {
		require.Equal(t, OperationTargetCheckouts, request.TargetKind)
		require.Equal(t, []string{first, second}, request.Paths)
		return []OperationPlanTarget{
			{Path: first, Status: OperationPlanReady, Current: "before", Proposed: "after",
				Apply: func(context.Context) error { applied = append(applied, first); return nil }},
			{Path: second, Status: OperationPlanReady, Current: "before", Proposed: "after",
				Apply: func(context.Context) error {
					applied = append(applied, second)
					return errors.New("origin changed after review")
				}},
		}, nil
	}
	server, err := NewServer(options)
	require.NoError(t, err)
	now := time.Now()
	server.operations.now = func() time.Time { return now }

	preview, err := json.Marshal(OperationPlanRequest{
		Kind: AuditChangeKindConvertProtocol, TargetKind: OperationTargetCheckouts,
		Paths: []string{first, second}, SourceProtocol: "ssh", TargetProtocol: "https",
	})
	require.NoError(t, err)
	plan := sendRepositoryOperationRequest(server, "/api/operation-plans", "", string(preview))
	require.Equal(t, http.StatusCreated, plan.Code, plan.Body.String())
	var prepared struct {
		ID      string
		Targets []OperationPlanTarget
	}
	require.NoError(t, json.Unmarshal(plan.Body.Bytes(), &prepared))
	require.NotEmpty(t, prepared.ID)
	require.Len(t, prepared.Targets, 2)
	require.Equal(t, "after", prepared.Targets[0].Proposed)
	require.Empty(t, applied)
	require.Equal(t, "/api/operation-plans/"+prepared.ID, plan.Header().Get("Location"))

	apply := `{"plan_id":"` + prepared.ID + `"}`
	result := sendRepositoryOperationRequest(server, "/api/operations", "apply-1", apply)
	require.Equal(t, http.StatusConflict, result.Code, result.Body.String())
	var recorded AuditChangeApplyResponse
	require.NoError(t, json.Unmarshal(result.Body.Bytes(), &recorded))
	require.NotEmpty(t, recorded.OperationID)
	require.Equal(t, []string{first, second}, applied)
	require.Equal(t, "succeeded", recorded.Results[0].Status)
	require.Equal(t, "failed", recorded.Results[1].Status)

	retry := sendRepositoryOperationRequest(server, "/api/operations", "apply-1", apply)
	require.Equal(t, result.Code, retry.Code)
	require.JSONEq(t, result.Body.String(), retry.Body.String())
	otherKey := sendRepositoryOperationRequest(server, "/api/operations", "apply-2", apply)
	require.Equal(t, http.StatusConflict, otherKey.Code)
	require.Contains(t, otherKey.Body.String(), "already submitted")

	now = now.Add(planLifetime)
	expired := httptest.NewRecorder()
	server.Handler().ServeHTTP(expired, httptest.NewRequest(http.MethodGet, plan.Header().Get("Location"), nil))
	require.Equal(t, http.StatusNotFound, expired.Code)
	expiredRetry := sendRepositoryOperationRequest(server, "/api/operations", "apply-1", apply)
	require.Equal(t, result.Code, expiredRetry.Code)
	require.JSONEq(t, result.Body.String(), expiredRetry.Body.String())
	require.Equal(t, []string{first, second}, applied)
}

func TestRepositoryOperationCanceledAfterPlanExpiresReturnsMissingPlan(t *testing.T) {
	now := time.Now()
	service := newOperationService(nil, nil, func() time.Time { return now })
	plan := service.storePlan(AuditChangeKindConvertProtocol, []OperationPlanTarget{
		{Path: t.TempDir(), Status: OperationPlanReady, Apply: func(context.Context) error {
			t.Error("expired plan ran")
			return nil
		}},
	})
	now = now.Add(planLifetime)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	response, status, err := service.apply(ctx, "expired-plan", operationSubmission{PlanID: plan.ID})
	require.ErrorIs(t, err, errOperationPlanMissing)
	require.Equal(t, http.StatusNotFound, status)
	require.Empty(t, response.OperationID)
	require.Empty(t, service.byKey)
}

func TestRepositoryOperationCanceledWhileQueuedConsumesPlan(t *testing.T) {
	service := newOperationService(nil, nil, time.Now)
	plan := service.storePlan(AuditChangeKindConvertProtocol, []OperationPlanTarget{
		{Path: t.TempDir(), Status: OperationPlanReady, Apply: func(context.Context) error {
			t.Error("canceled plan reached execution")
			return nil
		}},
	})
	service.gate <- struct{}{}
	queuedContext, cancel := context.WithCancel(t.Context())
	defer cancel()
	request := operationSubmission{PlanID: plan.ID}
	type applyResult struct {
		response AuditChangeApplyResponse
		status   int
		err      error
	}
	finished := make(chan applyResult, 1)
	go func() {
		response, status, err := service.apply(queuedContext, "submitted", request)
		finished <- applyResult{response, status, err}
	}()
	require.Eventually(t, func() bool {
		service.mu.Lock()
		defer service.mu.Unlock()
		return service.byKey["submitted"] != nil
	}, time.Second, time.Millisecond)
	cancel()
	first := <-finished
	require.NoError(t, first.err)
	require.Equal(t, http.StatusRequestTimeout, first.status)
	require.NotEmpty(t, first.response.OperationID)
	require.Equal(t, "canceled", first.response.Status)
	require.Len(t, first.response.Results, 1)
	require.Equal(t, "skipped", first.response.Results[0].Status)
	require.Equal(t, plan.Targets[0].Path, first.response.Results[0].Path)

	replay, status, err := service.apply(t.Context(), "submitted", request)
	require.NoError(t, err)
	require.Equal(t, first.status, status)
	require.Equal(t, first.response, replay)
	<-service.gate

	for _, ctx := range []context.Context{t.Context(), queuedContext} {
		response, status, err := service.apply(ctx, "unreviewed-retry", request)
		require.ErrorContains(t, err, "already submitted")
		require.Equal(t, http.StatusConflict, status)
		require.Empty(t, response.OperationID)
	}
}

func sendRepositoryOperationRequest(server *Server, path, key, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	return recorder
}
