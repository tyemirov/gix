package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/require"

	"github.com/tyemirov/gix/internal/web"
)

const (
	checkoutOperationsSelector = "#checkout-operations"
	checkedOperationsSelector  = "#checked-operations"
	folderOperationsSelector   = "#folder-operations"
	operationPickerSelector    = "#workspace-operation"
	operationPreviewSelector   = "#operation-preview"
	operationApplySelector     = "#operation-apply"
	operationRetrySelector     = "#operation-retry-failed"
	operationResumeSelector    = "#operation-resume"
	repositoriesEntrySelector  = "#repositories-enter"
	originPlanHTTPSFixture     = "https://github.com/example/"
)

func TestWebInterfaceBrowserReviewsExactCheckoutCheckedAndFolderOperations(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	fleet := canonicalPath(t, t.TempDir())
	alpha := createTestRepository(t, filepath.Join(fleet, "alpha + review #1"))
	runGitCommand(t, alpha, "remote", "add", "origin", originPlanFixtureSSH+"alpha.git")
	createTestBranch(t, alpha, "topic/operations")
	dirtyFile, err := os.Create(filepath.Join(alpha, "pending # note.txt"))
	require.NoError(t, err)
	require.NoError(t, dirtyFile.Close())
	nested := newOriginPlanCheckout(t, alpha, "nested")
	beta := newOriginPlanCheckout(t, fleet, "beta")
	audits := make(chan web.AuditInspectionRequest, 4)
	server, _ := newBrowserTestServerWithOptions(t, fleet, []string{fleet},
		func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
			audits <- request
			return auditLifecycleFindings(request)
		}, nil)
	defer server.Close()

	browser := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browser, chromedp.Navigate(server.URL)))
	waitForRepositoryTreeState(t, browser, []string{"alpha + review #1", "beta"}, nil, "")
	require.NoError(t, chromedp.Run(browser,
		setControlValue(repoFilterSelectorConstant, "beta"),
		chromedp.Click("#repo-check-matching", chromedp.ByQuery),
		setControlValue(repoFilterSelectorConstant, ""),
		chromedp.WaitVisible(`[data-repo-tree-checkbox="beta"][aria-checked="true"]`, chromedp.ByQuery),
		chromedp.Click(`[data-repo-tree-node="alpha + review #1"]`, chromedp.ByQuery),
		chromedp.WaitVisible("#checkout-details", chromedp.ByQuery),
	))
	details, err := readTextContent(browser, "#checkout-details")
	require.NoError(t, err)
	require.Contains(t, details, "topic/operations")
	require.Contains(t, details, "pending # note.txt")
	require.Contains(t, details, originPlanFixtureSSH+"alpha.git")
	checked, err := readTextContent(browser, "#checked-count")
	require.NoError(t, err)
	require.Equal(t, "1 checked", checked)

	require.NoError(t, chromedp.Run(browser,
		chromedp.Click(checkoutOperationsSelector, chromedp.ByQuery),
		chromedp.Click(operationPreviewSelector, chromedp.ByQuery),
	))
	audit := nextAuditLifecycleRequest(t, audits)
	require.True(t, audit.Exact)
	require.False(t, audit.IncludeAll)
	require.Equal(t, []string{alpha}, audit.Roots)

	require.NoError(t, chromedp.Run(browser, chromedp.Click(repositoriesEntrySelector, chromedp.ByQuery)))
	previewBrowserOriginConversion(t, browser, checkoutOperationsSelector)
	require.Equal(t, map[string]string{alpha: "ready"}, browserOperationStatuses(t, browser))
	preview, err := readTextContent(browser, "#operation-targets")
	require.NoError(t, err)
	require.Contains(t, preview, originPlanFixtureSSH+"alpha.git")
	require.Contains(t, preview, originPlanHTTPSFixture+"alpha.git")
	require.Equal(t, originPlanFixtureSSH+"alpha.git", browserOrigin(t, alpha), "preview must leave Git unchanged")
	require.NoError(t, chromedp.Run(browser, chromedp.Click(operationApplySelector, chromedp.ByQuery)))
	waitForBrowserPlannerState(t, browser, "completed")
	require.Equal(t, map[string]string{alpha: "succeeded"}, browserOperationStatuses(t, browser))
	require.Equal(t, originPlanHTTPSFixture+"alpha.git", browserOrigin(t, alpha))
	require.Equal(t, originPlanFixtureSSH+"nested.git", browserOrigin(t, nested))
	require.Equal(t, originPlanFixtureSSH+"beta.git", browserOrigin(t, beta))

	require.NoError(t, chromedp.Run(browser,
		chromedp.Click(repositoriesEntrySelector, chromedp.ByQuery),
		chromedp.Poll(`document.querySelector("#checkout-origin").textContent === "https://github.com/example/alpha.git"`, nil),
		clickRepositoryTreeCheckbox("alpha + review #1"),
	))
	previewBrowserOriginConversion(t, browser, checkedOperationsSelector)
	require.Equal(t, map[string]string{alpha: "skipped", beta: "ready"}, browserOperationStatuses(t, browser))
	require.NoError(t, chromedp.Run(browser, chromedp.Click(operationApplySelector, chromedp.ByQuery)))
	waitForBrowserPlannerState(t, browser, "completed")
	require.Equal(t, map[string]string{alpha: "skipped", beta: "succeeded"}, browserOperationStatuses(t, browser))
	require.Equal(t, originPlanHTTPSFixture+"beta.git", browserOrigin(t, beta))
	require.Equal(t, originPlanFixtureSSH+"nested.git", browserOrigin(t, nested))

	previewBrowserOriginConversion(t, browser, folderOperationsSelector)
	require.Equal(t, map[string]string{alpha: "skipped", beta: "skipped", nested: "ready"}, browserOperationStatuses(t, browser))
	require.NoError(t, chromedp.Run(browser, chromedp.EmulateViewport(390, 900)))
	var plannerFitsNarrowViewport bool
	require.NoError(t, chromedp.Run(browser, chromedp.Evaluate(`(() => {
		const apply = document.querySelector("#operation-apply").getBoundingClientRect();
		const root = document.documentElement;
		return root.scrollWidth <= root.clientWidth && apply.width > 0 && apply.left >= 0 && apply.right <= innerWidth;
	})()`, &plannerFitsNarrowViewport)))
	require.True(t, plannerFitsNarrowViewport)
}

func TestWebInterfaceBrowserRecoversUnconfirmedOperationAndReplansOnlyFailures(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	fleet := canonicalPath(t, t.TempDir())
	alpha := newOriginPlanCheckout(t, fleet, "alpha")
	beta := newOriginPlanCheckout(t, fleet, "beta")
	server, _ := newBrowserTestServerWithOptions(t, fleet, []string{fleet}, nil, nil)
	defer server.Close()

	browser := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browser, chromedp.Navigate(server.URL)))
	waitForRepositoryTreeState(t, browser, []string{"alpha", "beta"}, nil, "")
	require.NoError(t, chromedp.Run(browser,
		clickRepositoryTreeCheckbox("alpha"),
		clickRepositoryTreeCheckbox("beta"),
	))
	previewBrowserOriginConversion(t, browser, checkedOperationsSelector)
	require.Equal(t, map[string]string{alpha: "ready", beta: "ready"}, browserOperationStatuses(t, browser))
	runGitCommand(t, beta, "remote", "set-url", "origin", originPlanFixtureSSH+"updated-beta.git")
	require.NoError(t, chromedp.Run(browser,
		chromedp.Evaluate(`(() => {
			const request = window.fetch.bind(window);
			window.operationAttempts = [];
			window.fetch = async (url, options) => {
				const response = await request(url, options);
				if (url !== "/api/operations") return response;
				window.operationAttempts.push({key: new Headers(options.headers).get("Idempotency-Key"), body: options.body});
				if (window.operationAttempts.length === 1) throw new Error("Lost apply reply");
				return response;
			};
		})()`, nil),
		chromedp.Click(operationApplySelector, chromedp.ByQuery),
	))
	waitForBrowserPlannerState(t, browser, "unconfirmed")
	require.Equal(t, originPlanHTTPSFixture+"alpha.git", browserOrigin(t, alpha))
	require.Equal(t, originPlanFixtureSSH+"updated-beta.git", browserOrigin(t, beta))
	require.NoError(t, chromedp.Run(browser,
		chromedp.Click(repositoriesEntrySelector, chromedp.ByQuery),
		chromedp.Click("#clear-checked", chromedp.ByQuery),
		chromedp.Click(operationResumeSelector, chromedp.ByQuery),
	))
	label, err := readTextContent(browser, operationApplySelector)
	require.NoError(t, err)
	require.Equal(t, "Retry original operation", label)
	require.NoError(t, chromedp.Run(browser, chromedp.Click(operationApplySelector, chromedp.ByQuery)))
	waitForBrowserPlannerState(t, browser, "completed")
	require.Equal(t, map[string]string{alpha: "succeeded", beta: "failed"}, browserOperationStatuses(t, browser))
	var attempts []struct{ Key, Body string }
	require.NoError(t, chromedp.Run(browser, chromedp.Evaluate("window.operationAttempts", &attempts)))
	require.Len(t, attempts, 2)
	require.NotEmpty(t, attempts[0].Key)
	require.Equal(t, attempts[0], attempts[1])

	require.NoError(t, chromedp.Run(browser, chromedp.Click(operationRetrySelector, chromedp.ByQuery)))
	waitForBrowserPlannerState(t, browser, "review")
	require.Equal(t, map[string]string{beta: "ready"}, browserOperationStatuses(t, browser))
	require.NoError(t, chromedp.Run(browser, chromedp.Click(operationApplySelector, chromedp.ByQuery)))
	waitForBrowserPlannerState(t, browser, "completed")
	require.Equal(t, map[string]string{beta: "succeeded"}, browserOperationStatuses(t, browser))
	require.Equal(t, originPlanHTTPSFixture+"alpha.git", browserOrigin(t, alpha))
	require.Equal(t, originPlanHTTPSFixture+"updated-beta.git", browserOrigin(t, beta))
}

func TestWebInterfaceBrowserKeepsCheckedPathWhenCatalogReusesID(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	fleet := canonicalPath(t, t.TempDir())
	earlierFolder, err := os.MkdirTemp(fleet, "a-group")
	require.NoError(t, err)
	checked := newOriginPlanCheckout(t, fleet, "z-checked")
	fixture, original := newBrowserTestServerWithOptions(t, fleet, []string{fleet}, nil, nil)
	defer fixture.Close()
	require.Len(t, original.Repositories, 1)
	priorID := original.Repositories[0].ID
	// Keep the group visible to shallow browsing while its new checkout awaits the catalog.
	newOriginPlanCheckout(t, earlierFolder, "z-sentinel")
	application := NewApplication()
	browse := application.newWebDirectoryBrowser()
	finishCatalog := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.URL.Path == "/api/repos":
			select {
			case <-request.Context().Done():
				return
			case <-finishCatalog:
			}
			writer.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(writer).Encode(application.repositoryCatalog(request.Context(), []string{fleet}))
		case request.URL.Path == "/api/folders" && request.URL.Query().Get("path") == fleet:
			listing := browse(request.Context(), fleet)
			for _, folder := range listing.Folders {
				if folder.Path == checked {
					folder.Repository.ID = priorID
				}
			}
			writer.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(writer).Encode(listing)
		default:
			fixture.Config.Handler.ServeHTTP(writer, request)
		}
	}))
	defer server.Close()
	defer closeIfUnsignaled(finishCatalog)

	browser := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browser, chromedp.Navigate(server.URL)))
	waitForRepositoryTreeState(t, browser, []string{"z-checked"}, []string{"a-earlier"}, "")
	require.NoError(t, chromedp.Run(browser, clickRepositoryTreeCheckbox("z-checked")))
	newOriginPlanCheckout(t, earlierFolder, "a-earlier")
	close(finishCatalog)
	require.Eventually(t, func() bool {
		count, err := readTextContent(browser, repoCountSelectorConstant)
		return err == nil && count == "3"
	}, browserReadyTimeoutConstant, browserReadyPollIntervalConstant)

	previewBrowserOriginConversion(t, browser, checkedOperationsSelector)
	require.Equal(t, map[string]string{checked: "ready"}, browserOperationStatuses(t, browser))
	count, err := readTextContent(browser, "#checked-count")
	require.NoError(t, err)
	require.Equal(t, "1 checked", count)
}

func previewBrowserOriginConversion(t *testing.T, browser context.Context, entry string) {
	t.Helper()
	require.NoError(t, chromedp.Run(browser,
		chromedp.Click(entry, chromedp.ByQuery),
		chromedp.WaitReady(operationPickerSelector+` option[value="convert_protocol"]`, chromedp.ByQuery),
		setControlValue(operationPickerSelector, "convert_protocol"),
		setControlValue("#operation-transition", "ssh:https"),
		chromedp.Click(operationPreviewSelector, chromedp.ByQuery),
	))
	waitForBrowserPlannerState(t, browser, "review")
}

func waitForBrowserPlannerState(t *testing.T, browser context.Context, state string) {
	t.Helper()
	require.NoError(t, chromedp.Run(browser, chromedp.WaitReady(`#operation-status[data-state="`+state+`"]`, chromedp.ByQuery)))
}

func browserOperationStatuses(t *testing.T, browser context.Context) map[string]string {
	t.Helper()
	var statuses map[string]string
	require.NoError(t, chromedp.Run(browser, chromedp.Evaluate(`Object.fromEntries(
		[...document.querySelectorAll("#operation-targets [data-operation-path]")].map(
			(row) => [row.dataset.operationPath, row.dataset.operationStatus]
		)
	)`, &statuses)))
	return statuses
}

func browserOrigin(t *testing.T, checkout string) string {
	t.Helper()
	return strings.TrimSpace(runGitCommandOutput(t, checkout, "remote", "get-url", "origin"))
}
