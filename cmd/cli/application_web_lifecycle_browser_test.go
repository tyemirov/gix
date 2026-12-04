package cli

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/require"

	"github.com/tyemirov/gix/internal/web"
)

func TestWebInterfaceBrowserLifecyclePreservesDraftAcrossInspectionAndReload(t *testing.T) {
	browserContext, serverURL := openAuditLifecycleFixture(t, nil, nil)
	startAuditLifecycleInspection(t, browserContext)
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Click(auditQueueRenameSelectorConstant, chromedp.ByQuery),
		setCheckboxValue(auditQueueIncludeOwnerSelectorConstant, true),
	))

	require.NoError(t, chromedp.Run(browserContext, chromedp.Evaluate("window.dispatchEvent(new Event('online'))", nil)))
	startAuditLifecycleInspection(t, browserContext)
	requireAuditLifecycleDraft(t, browserContext, true)
	require.NoError(t, chromedp.Run(browserContext, chromedp.Navigate(serverURL)))
	startAuditLifecycleInspection(t, browserContext)
	requireAuditLifecycleDraft(t, browserContext, true)
}

func TestWebInterfaceBrowserLifecycleRequiresDeleteConfirmationAfterReload(t *testing.T) {
	browserContext, serverURL := openAuditLifecycleFixture(t, func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
		return web.AuditInspectionResponse{Roots: request.Roots, Rows: []web.AuditInspectionRow{{
			Path: filepath.Join(request.Roots[0], "unused"), FolderName: "unused",
		}}}
	}, nil)
	startAuditLifecycleInspection(t, browserContext)
	const confirmation = "[data-queue-confirm-delete]"
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Click(auditQueueDeleteSelectorConstant, chromedp.ByQuery),
		setCheckboxValue(confirmation, true),
		chromedp.WaitEnabled(auditQueueApplySelectorConstant, chromedp.ByQuery),
		chromedp.Navigate(serverURL),
	))
	startAuditLifecycleInspection(t, browserContext)
	var confirmed, disabled bool
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Evaluate("document.querySelector('[data-queue-confirm-delete]').checked", &confirmed),
		chromedp.Evaluate("document.querySelector('#audit-queue-apply').disabled", &disabled),
	))
	require.False(t, confirmed)
	require.True(t, disabled)
}

func TestWebInterfaceBrowserLifecycleKeepsNewerDraftAfterApply(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	defer closeIfUnsignaled(finish)
	browserContext, _ := openAuditLifecycleFixture(t, nil, func(ctx context.Context, request web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
		close(started)
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return auditLifecycleResult(request, "succeeded")
	})
	startAuditLifecycleInspection(t, browserContext)
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Click(auditQueueRenameSelectorConstant, chromedp.ByQuery),
		chromedp.Click(auditQueueApplySelectorConstant, chromedp.ByQuery),
	))
	waitAuditLifecycleSignal(t, started)
	require.NoError(t, chromedp.Run(browserContext, setCheckboxValue(auditQueueIncludeOwnerSelectorConstant, true)))
	close(finish)
	waitAuditLifecycleStatus(t, browserContext, "succeeded")
	requireAuditLifecycleDraft(t, browserContext, true)
}

func TestWebInterfaceBrowserLifecycleRefreshesSubmittedScope(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	defer closeIfUnsignaled(finish)
	requests := make(chan web.AuditInspectionRequest, 10)
	browserContext, _ := openAuditLifecycleFixture(t, func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
		requests <- request
		return auditLifecycleFindings(request)
	}, func(ctx context.Context, request web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
		close(started)
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return auditLifecycleResult(request, "succeeded")
	})
	startAuditLifecycleInspection(t, browserContext)
	require.False(t, nextAuditLifecycleRequest(t, requests).IncludeAll)
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Click(auditQueueRenameSelectorConstant, chromedp.ByQuery),
		chromedp.Click(auditQueueApplySelectorConstant, chromedp.ByQuery),
	))
	waitAuditLifecycleSignal(t, started)
	require.NoError(t, chromedp.Run(browserContext, setCheckboxValue(auditIncludeAllSelectorConstant, true)))
	startAuditLifecycleInspection(t, browserContext)
	require.True(t, nextAuditLifecycleRequest(t, requests).IncludeAll)

	close(finish)
	refreshed := nextAuditLifecycleRequest(t, requests)
	require.False(t, refreshed.IncludeAll, "apply must re-inspect the submitted scope")
	waitAuditLifecycleStatus(t, browserContext, "succeeded")
}

func TestWebInterfaceBrowserLifecycleKeepsFailedDraftWhenRowDisappears(t *testing.T) {
	var applied atomic.Bool
	browserContext, _ := openAuditLifecycleFixture(t, func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
		if applied.Load() {
			return web.AuditInspectionResponse{Roots: request.Roots}
		}
		return auditLifecycleFindings(request)
	}, func(_ context.Context, request web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
		applied.Store(true)
		return auditLifecycleResult(request, "failed")
	})
	startAuditLifecycleInspection(t, browserContext)
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Click(auditQueueRenameSelectorConstant, chromedp.ByQuery),
		chromedp.Click(auditQueueApplySelectorConstant, chromedp.ByQuery),
	))
	waitAuditLifecycleStatus(t, browserContext, "failed")
	requireAuditLifecycleDraft(t, browserContext, false)
}

func TestWebInterfaceBrowserLifecycleRejectsUnacknowledgedApply(t *testing.T) {
	browserContext, _ := openAuditLifecycleFixture(t, nil, func(_ context.Context, _ web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
		return web.AuditChangeApplyResponse{}
	})
	startAuditLifecycleInspection(t, browserContext)
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Click(auditQueueRenameSelectorConstant, chromedp.ByQuery),
		chromedp.Click(auditQueueApplySelectorConstant, chromedp.ByQuery),
	))
	require.Eventually(t, func() bool {
		status, err := readTextContent(browserContext, runStatusSelectorConstant)
		return err == nil && status != "idle" && status != "loading"
	}, 4*time.Second, 50*time.Millisecond)
	status, err := readTextContent(browserContext, runStatusSelectorConstant)
	require.NoError(t, err)
	require.Equal(t, "unconfirmed", status)
	requireAuditLifecycleDraft(t, browserContext, false)
}

func TestWebInterfaceBrowserLifecycleRejectsApplyResultForDifferentPath(t *testing.T) {
	browserContext, _ := openAuditLifecycleFixture(t, nil, func(_ context.Context, request web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
		response := auditLifecycleResult(request, "succeeded")
		response.Results[0].Path += "-other"
		return response
	})
	startAuditLifecycleInspection(t, browserContext)
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Click(auditQueueRenameSelectorConstant, chromedp.ByQuery),
		chromedp.Click(auditQueueApplySelectorConstant, chromedp.ByQuery),
	))
	waitAuditLifecycleStatus(t, browserContext, "unconfirmed")
	requireAuditLifecycleDraft(t, browserContext, false)
}

func TestWebInterfaceBrowserLifecycleChecksOriginalBatchAfterLostReply(t *testing.T) {
	var executions atomic.Int32
	browserContext, _ := openAuditLifecycleFixture(t, nil, func(_ context.Context, request web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
		executions.Add(1)
		return auditLifecycleResult(request, "succeeded")
	})
	startAuditLifecycleInspection(t, browserContext)
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Evaluate(`(() => {
			const fetchRequest = window.fetch.bind(window);
			window.applyAttempts = [];
			window.fetch = async (url, options) => {
				const response = await fetchRequest(url, options);
				if (url !== '/api/operations') return response;
				window.applyAttempts.push({key: new Headers(options.headers).get('Idempotency-Key'), body: options.body});
				if (window.applyAttempts.length === 1) throw new Error('Lost apply reply');
				return response;
			};
		})()`, nil),
		chromedp.Click(auditQueueRenameSelectorConstant, chromedp.ByQuery),
		chromedp.Click(auditQueueApplySelectorConstant, chromedp.ByQuery),
	))
	waitAuditLifecycleStatus(t, browserContext, "unconfirmed")
	label, err := readTextContent(browserContext, auditQueueApplySelectorConstant)
	require.NoError(t, err)
	require.Equal(t, "Retry original batch", label)
	require.NoError(t, chromedp.Run(browserContext,
		setCheckboxValue(auditQueueIncludeOwnerSelectorConstant, true),
		chromedp.Click(auditQueueApplySelectorConstant, chromedp.ByQuery),
	))
	waitAuditLifecycleStatus(t, browserContext, "succeeded")
	var attempts []struct{ Key, Body string }
	require.NoError(t, chromedp.Run(browserContext, chromedp.Evaluate("window.applyAttempts", &attempts)))
	require.Len(t, attempts, 2)
	require.NotEmpty(t, attempts[0].Key)
	require.Equal(t, attempts[0], attempts[1])
	require.EqualValues(t, 1, executions.Load())
	requireAuditLifecycleDraft(t, browserContext, true)
}

func TestWebInterfaceBrowserLifecycleSupersedesEarlierInspection(t *testing.T) {
	started, canceled := make(chan struct{}), make(chan struct{})
	browserContext, _ := openAuditLifecycleFixture(t, func(ctx context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
		if request.IncludeAll {
			close(started)
			select {
			case <-ctx.Done():
				close(canceled)
			case <-time.After(8 * time.Second):
			}
		}
		return auditLifecycleFindings(request)
	}, nil)
	startAuditLifecycleInspection(t, browserContext)

	require.NoError(t, chromedp.Run(browserContext,
		setCheckboxValue(auditIncludeAllSelectorConstant, true),
	))
	waitAuditLifecycleSignal(t, started)
	require.NoError(t, chromedp.Run(browserContext,
		setCheckboxValue(auditIncludeAllSelectorConstant, false),
	))
	waitAuditLifecycleSignal(t, canceled)
}

func openAuditLifecycleFixture(t *testing.T, inspect web.AuditInspector, apply web.AuditChangeExecutor) (context.Context, string) {
	t.Helper()
	path := createTestRepository(t, filepath.Join(t.TempDir(), "workspace", "example"))
	if inspect == nil {
		inspect = func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
			return auditLifecycleFindings(request)
		}
	}
	server, _ := newBrowserTestServerWithAuditHandlers(t, path, inspect, apply)
	t.Cleanup(server.Close)
	browserContext := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browserContext, chromedp.Navigate(server.URL)))
	waitForAuditWorkspaceReady(t, browserContext, path)
	return browserContext, server.URL
}

func auditLifecycleFindings(request web.AuditInspectionRequest) web.AuditInspectionResponse {
	return web.AuditInspectionResponse{Roots: request.Roots, Rows: []web.AuditInspectionRow{
		{
			Path: request.Roots[0], FolderName: "example", IsGitRepository: true,
			FinalGitHubRepository: "canonical/example", OriginRemoteStatus: "configured", NameMatches: "no",
			RemoteDefaultBranch: "main", LocalBranch: "main", InSync: "yes", RemoteProtocol: "ssh",
			OriginMatchesCanonical: "yes", WorktreeDirty: "no",
		},
	}}
}

func auditLifecycleResult(request web.AuditChangeApplyRequest, status string) web.AuditChangeApplyResponse {
	change := request.Changes[0]
	return web.AuditChangeApplyResponse{Results: []web.AuditChangeApplyResult{
		{ID: change.ID, Kind: change.Kind, Path: change.Path, Status: status},
	}}
}

func startAuditLifecycleInspection(t *testing.T, browserContext context.Context) {
	t.Helper()
	openBrowserAudit(t, browserContext)
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.WaitVisible(auditInspectionStatusSelectorConstant+`[data-state="ready"]`, chromedp.ByQuery),
	))
}

func requireAuditLifecycleDraft(t *testing.T, browserContext context.Context, includeOwner bool) {
	t.Helper()
	summary, err := readTextContent(browserContext, auditQueueSummarySelectorConstant)
	require.NoError(t, err)
	require.Equal(t, "1 queued action", summary)
	var checked bool
	require.NoError(t, chromedp.Run(browserContext, chromedp.Evaluate(
		"document.querySelector('[data-queue-include-owner]').checked", &checked,
	)))
	require.Equal(t, includeOwner, checked)
}

func waitAuditLifecycleStatus(t *testing.T, browserContext context.Context, expected string) {
	t.Helper()
	require.Eventually(t, func() bool {
		text, err := readTextContent(browserContext, runStatusSelectorConstant)
		return err == nil && text == expected
	}, 5*time.Second, 50*time.Millisecond)
}

func waitAuditLifecycleSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for the audit fixture")
	}
}

func nextAuditLifecycleRequest(t *testing.T, requests <-chan web.AuditInspectionRequest) web.AuditInspectionRequest {
	t.Helper()
	select {
	case request := <-requests:
		return request
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for an inspection request")
		return web.AuditInspectionRequest{}
	}
}

func closeIfUnsignaled(signal chan struct{}) {
	select {
	case <-signal:
	default:
		close(signal)
	}
}
