package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func operationTestServer(t *testing.T, apply AuditChangeExecutor) *Server {
	t.Helper()
	options := testServerOptions()
	options.ApplyAuditChanges = apply
	server, err := NewServer(options)
	require.NoError(t, err)
	return server
}

func operationRequest(server *Server, ctx context.Context, key, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/api/operations", strings.NewReader(body)).WithContext(ctx)
	request.Header.Set("Content-Type", "application/json")
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	return response
}

func auditOperationTestBody(t *testing.T) string {
	t.Helper()
	body, err := json.Marshal(AuditChangeApplyRequest{Changes: []AuditQueuedChange{
		{ID: "one", Kind: AuditChangeKindDeleteFolder, Path: t.TempDir(), ConfirmDelete: true},
	}})
	require.NoError(t, err)
	return string(body)
}

func TestWebAuditOperationRetainsResultForIdempotentRetry(t *testing.T) {
	operationTestBody := auditOperationTestBody(t)
	var calls atomic.Int32
	server := operationTestServer(t, func(ctx context.Context, request AuditChangeApplyRequest) AuditChangeApplyResponse {
		calls.Add(1)
		return AuditChangeApplyResponse{Results: []AuditChangeApplyResult{{ID: request.Changes[0].ID, Status: "succeeded"}}}
	})
	first := operationRequest(server, context.Background(), "operation-one", operationTestBody)
	require.Equal(t, http.StatusCreated, first.Code, first.Body.String())
	require.NotEmpty(t, first.Header().Get("Location"))
	repeated := operationRequest(server, context.Background(), "operation-one", operationTestBody)
	require.Equal(t, first.Body.String(), repeated.Body.String())
	canceledContext, cancel := context.WithCancel(t.Context())
	cancel()
	canceledRetry := operationRequest(server, canceledContext, "operation-one", operationTestBody)
	require.Equal(t, first.Code, canceledRetry.Code, canceledRetry.Body.String())
	require.Equal(t, first.Body.String(), canceledRetry.Body.String())
	require.EqualValues(t, 1, calls.Load())
	read := httptest.NewRecorder()
	server.Handler().ServeHTTP(read, httptest.NewRequest(http.MethodGet, first.Header().Get("Location"), nil))
	require.Equal(t, http.StatusOK, read.Code)
	require.JSONEq(t, first.Body.String(), read.Body.String())
	changed := operationRequest(server, context.Background(), "operation-one", strings.Replace(operationTestBody, `"one"`, `"two"`, 1))
	require.Equal(t, http.StatusConflict, changed.Code)
	require.EqualValues(t, 1, calls.Load())
}

func TestWebAuditOperationReplaysAfterPathsBecomeAliases(t *testing.T) {
	firstPath, secondPath, body := auditOperationTwoPaths(t)
	var calls atomic.Int32
	server := operationTestServer(t, func(context.Context, AuditChangeApplyRequest) AuditChangeApplyResponse {
		calls.Add(1)
		return AuditChangeApplyResponse{}
	})
	first := operationRequest(server, t.Context(), "original", body)
	require.Equal(t, http.StatusCreated, first.Code, first.Body.String())
	require.NoError(t, os.Remove(secondPath))
	require.NoError(t, os.Symlink(firstPath, secondPath))

	replayed := operationRequest(server, t.Context(), "original", body)
	require.Equal(t, first.Code, replayed.Code, replayed.Body.String())
	require.Equal(t, first.Header().Get("Location"), replayed.Header().Get("Location"))
	require.JSONEq(t, first.Body.String(), replayed.Body.String())

	newOperation := operationRequest(server, t.Context(), "new", body)
	require.Equal(t, http.StatusUnprocessableEntity, newOperation.Code, newOperation.Body.String())
	require.Empty(t, newOperation.Header().Get("Location"))
	require.EqualValues(t, 1, calls.Load())
}

func TestWebAuditOperationValidatesQueuedPathsAtDispatch(t *testing.T) {
	firstPath, secondPath, body := auditOperationTwoPaths(t)
	operationTestBody := auditOperationTestBody(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	server := operationTestServer(t, func(ctx context.Context, request AuditChangeApplyRequest) AuditChangeApplyResponse {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return AuditChangeApplyResponse{}
	})
	blocker, queued := make(chan *httptest.ResponseRecorder, 1), make(chan *httptest.ResponseRecorder, 1)
	go func() { blocker <- operationRequest(server, ctx, "blocker", operationTestBody) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go func() { queued <- operationRequest(server, ctx, "queued", body) }()
	require.Eventually(t, func() bool {
		server.operations.mu.Lock()
		defer server.operations.mu.Unlock()
		return server.operations.byKey["queued"] != nil
	}, time.Second, time.Millisecond)
	require.NoError(t, os.Remove(secondPath))
	require.NoError(t, os.Symlink(firstPath, secondPath))
	close(release)
	require.Equal(t, http.StatusCreated, (<-blocker).Code)

	rejected := <-queued
	require.Equal(t, http.StatusUnprocessableEntity, rejected.Code, rejected.Body.String())
	require.Empty(t, rejected.Header().Get("Location"))
	var failure APIError
	require.NoError(t, json.Unmarshal(rejected.Body.Bytes(), &failure))
	require.Equal(t, "invalid_operation", failure.Code)
	require.EqualValues(t, 1, calls.Load())

	require.NoError(t, os.Remove(secondPath))
	require.NoError(t, os.Mkdir(secondPath, 0o755))
	retried := operationRequest(server, ctx, "queued", body)
	require.Equal(t, http.StatusCreated, retried.Code, retried.Body.String())
	require.EqualValues(t, 2, calls.Load())
}

func auditOperationTwoPaths(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	firstPath, secondPath := filepath.Join(root, "first"), filepath.Join(root, "second")
	require.NoError(t, os.Mkdir(firstPath, 0o755))
	require.NoError(t, os.Mkdir(secondPath, 0o755))
	body, err := json.Marshal(AuditChangeApplyRequest{Changes: []AuditQueuedChange{
		{ID: "first", Kind: AuditChangeKindCommitChanges, Path: firstPath},
		{ID: "second", Kind: AuditChangeKindCommitChanges, Path: secondPath},
	}})
	require.NoError(t, err)
	return firstPath, secondPath, string(body)
}

func TestWebAuditOperationValidatesBeforeCallback(t *testing.T) {
	operationTestBody := auditOperationTestBody(t)
	var calls atomic.Int32
	server := operationTestServer(t, func(context.Context, AuditChangeApplyRequest) AuditChangeApplyResponse {
		calls.Add(1)
		return AuditChangeApplyResponse{}
	})
	for _, scenario := range []struct{ key, body string }{
		{"", operationTestBody},
		{"invalid", `{"changes":[]}`},
		{"relative", `{"changes":[{"id":"valid","kind":"delete_folder","path":"/tmp/first","confirm_delete":true},{"id":"invalid","kind":"delete_folder","path":"../second","confirm_delete":true}]}`},
		{"unknown", `{"changes":[{"id":"x","kind":"delete_folder","path":"/tmp/a","confirm_delete":true,"unexpected":true}]}`},
	} {
		response := operationRequest(server, context.Background(), scenario.key, scenario.body)
		require.Equal(t, http.StatusUnprocessableEntity, response.Code, response.Body.String())
		var failure map[string]any
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &failure))
		require.NotEmpty(t, failure["code"])
		require.NotEmpty(t, failure["request_id"])
	}
	require.Zero(t, calls.Load())
}

func TestWebAuditOperationSerializesAndCancelsQueuedRequest(t *testing.T) {
	operationTestBody := auditOperationTestBody(t)
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	server := operationTestServer(t, func(context.Context, AuditChangeApplyRequest) AuditChangeApplyResponse {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return AuditChangeApplyResponse{Results: []AuditChangeApplyResult{{ID: "one", Status: "succeeded"}}}
	})
	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() { firstDone <- operationRequest(server, context.Background(), "first", operationTestBody) }()
	<-started
	secondContext, cancel := context.WithCancel(context.Background())
	cancel()
	second := operationRequest(server, secondContext, "second", operationTestBody)
	require.Equal(t, http.StatusRequestTimeout, second.Code, second.Body.String())
	close(release)
	require.Equal(t, http.StatusCreated, (<-firstDone).Code)
	require.EqualValues(t, 1, calls.Load())
}

func TestWebAuditOperationJoinsConcurrentDuplicate(t *testing.T) {
	operationTestBody := auditOperationTestBody(t)
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	server := operationTestServer(t, func(context.Context, AuditChangeApplyRequest) AuditChangeApplyResponse {
		calls.Add(1)
		close(started)
		<-release
		return AuditChangeApplyResponse{Results: []AuditChangeApplyResult{{ID: "one", Status: "succeeded"}}}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	first, second := make(chan *httptest.ResponseRecorder, 1), make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- operationRequest(server, ctx, "same", operationTestBody) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go func() { second <- operationRequest(server, ctx, "same", operationTestBody) }()
	close(release)
	firstResponse, secondResponse := <-first, <-second
	require.Equal(t, http.StatusCreated, firstResponse.Code)
	require.Equal(t, firstResponse.Body.String(), secondResponse.Body.String())
	require.EqualValues(t, 1, calls.Load())
}

func TestWebAuditOperationRetainsPartialFailure(t *testing.T) {
	operationTestBody := auditOperationTestBody(t)
	server := operationTestServer(t, func(context.Context, AuditChangeApplyRequest) AuditChangeApplyResponse {
		return AuditChangeApplyResponse{Results: []AuditChangeApplyResult{
			{ID: "one", Status: "succeeded"},
			{ID: "two", Status: "failed", Error: "the remote rejected publication"},
		}}
	})
	response := operationRequest(server, context.Background(), "partial", operationTestBody)
	require.Equal(t, http.StatusConflict, response.Code)
	repeated := operationRequest(server, context.Background(), "partial", operationTestBody)
	require.JSONEq(t, response.Body.String(), repeated.Body.String())
	var operation AuditChangeApplyResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &operation))
	require.Equal(t, "failed", operation.Status)
	require.Len(t, operation.Results, 2)
}

func TestWebAuditRejectsRetiredRoutesAndOversizedRequests(t *testing.T) {
	server := operationTestServer(t, func(context.Context, AuditChangeApplyRequest) AuditChangeApplyResponse {
		t.Fatal("invalid input reached the mutation callback")
		return AuditChangeApplyResponse{}
	})
	for _, path := range []string{"/api/audit/inspect", "/api/audit/apply"} {
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}")))
		require.Equal(t, http.StatusNotFound, response.Code)
	}
	response := operationRequest(server, context.Background(), "oversized", strings.Repeat(" ", (1<<20)+1)+"{}")
	require.Equal(t, http.StatusRequestEntityTooLarge, response.Code)
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
}

func TestWebAuditHTTPReturnsInspectionFailure(t *testing.T) {
	server := operationTestServer(t, func(context.Context, AuditChangeApplyRequest) AuditChangeApplyResponse {
		return AuditChangeApplyResponse{}
	})
	server.options.inspectAudit = func(context.Context, AuditInspectionRequest) AuditInspectionResponse {
		return AuditInspectionResponse{Error: "inspect repository /repo: worktree unavailable"}
	}
	request := httptest.NewRequest(http.MethodPost, "/api/audit/inspections", strings.NewReader(`{"roots":["/repo"]}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	require.Equal(t, http.StatusInternalServerError, response.Code)
	var failure APIError
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &failure))
	require.Equal(t, "inspection_failed", failure.Code)
	require.Contains(t, failure.Message, "/repo")
	require.NotEmpty(t, failure.RequestID)
}
