package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/require"

	"github.com/tyemirov/gix/internal/web"
)

func TestWebInterfaceBrowserLoadsAndRevalidatesSelectedScope(t *testing.T) {
	requests := make(chan web.AuditInspectionRequest, 8)
	browserContext, _ := openAuditLifecycleFixture(t, func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
		requests <- request
		return auditLifecycleFindings(request)
	}, nil)
	require.False(t, nextAuditLifecycleRequest(t, requests).IncludeAll)

	require.NoError(t, chromedp.Run(browserContext, setCheckboxValue(auditIncludeAllSelectorConstant, true)))
	require.True(t, nextAuditLifecycleRequest(t, requests).IncludeAll)
	require.NoError(t, chromedp.Run(browserContext, chromedp.Evaluate("window.dispatchEvent(new Event('online'))", nil)))
	require.True(t, nextAuditLifecycleRequest(t, requests).IncludeAll)
}

func TestWebInterfaceBrowserRecoversCatalogOnReconnect(t *testing.T) {
	path := createTestRepository(t, filepath.Join(t.TempDir(), "workspace", "example"))
	fixture, _ := newBrowserTestServer(t, path)
	defer fixture.Close()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/api/repos" && requests.Add(1) == 1 {
			http.Error(writer, "catalog temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		fixture.Config.Handler.ServeHTTP(writer, request)
	}))
	defer server.Close()

	browserContext := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Navigate(server.URL),
		chromedp.WaitVisible(auditInspectionStatusSelectorConstant+`[data-state="failed"]`, chromedp.ByQuery),
		chromedp.Evaluate("window.dispatchEvent(new Event('online'))", nil),
	))
	require.Eventually(t, func() bool { return requests.Load() == 2 }, 4*time.Second, 50*time.Millisecond)
	startAuditLifecycleInspection(t, browserContext)
	waitForRepositoryTreeState(t, browserContext, []string{"workspace", "example"}, nil, "example")
}

func TestWebInterfaceBrowserRendersCatalogBeforeFolderReadsFinish(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "workspace")
	repository := web.RepositoryDescriptor{
		ID: "repo", Name: "example", Path: filepath.Join(workspace, "example"),
	}
	folderReads := make(chan struct{}, 1)
	finishFolderReads := make(chan struct{})
	server, err := web.NewServer(web.ServerOptions{
		Address: testServerAddressConstant,
		LoadRepositories: func(context.Context) web.RepositoryCatalog {
			return web.RepositoryCatalog{
				LaunchPath: workspace, ExplorerRoot: workspace, Repositories: []web.RepositoryDescriptor{repository},
			}
		},
		BrowseDirectories: func(ctx context.Context, path string) web.DirectoryListing {
			select {
			case folderReads <- struct{}{}:
			default:
			}
			select {
			case <-finishFolderReads:
			case <-ctx.Done():
			}
			return web.DirectoryListing{Path: path}
		},
		InspectAudit: func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
			return web.AuditInspectionResponse{Roots: request.Roots}
		},
		ApplyAuditChanges: func(context.Context, web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
			return web.AuditChangeApplyResponse{}
		},
	})
	require.NoError(t, err)
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()
	defer close(finishFolderReads)

	browserContext := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browserContext, chromedp.Navigate(httpServer.URL)))
	select {
	case <-folderReads:
	case <-browserContext.Done():
		t.Fatal("workspace did not request a folder listing")
	}
	waitForRepositoryTreeState(t, browserContext, []string{"workspace", "example"}, nil, "workspace")
}

func TestWebInterfaceBrowserCancelsInitialCatalogOnPageHide(t *testing.T) {
	catalogStarted := make(chan struct{}, 1)
	catalogCanceled := make(chan struct{}, 1)
	server, err := web.NewServer(web.ServerOptions{
		Address: testServerAddressConstant,
		LoadRepositories: func(ctx context.Context) web.RepositoryCatalog {
			catalogStarted <- struct{}{}
			<-ctx.Done()
			catalogCanceled <- struct{}{}
			return web.RepositoryCatalog{}
		},
		BrowseDirectories: func(context.Context, string) web.DirectoryListing {
			return web.DirectoryListing{}
		},
		InspectAudit: func(context.Context, web.AuditInspectionRequest) web.AuditInspectionResponse {
			return web.AuditInspectionResponse{}
		},
		ApplyAuditChanges: func(context.Context, web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
			return web.AuditChangeApplyResponse{}
		},
	})
	require.NoError(t, err)
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()
	browserContext := newBrowserTestContext(t)
	defer chromedp.Cancel(browserContext)
	require.NoError(t, chromedp.Run(browserContext, chromedp.Navigate(httpServer.URL)))
	select {
	case <-catalogStarted:
	case <-browserContext.Done():
		t.Fatal("workspace did not request the catalog")
	}
	require.NoError(t, chromedp.Run(browserContext, chromedp.Evaluate("window.dispatchEvent(new Event('pagehide'))", nil)))
	select {
	case <-catalogCanceled:
	case <-browserContext.Done():
		t.Fatal("page hide did not cancel the catalog request")
	}
}

func TestWebInterfaceBrowserRecoversFolderListingOnReconnect(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "workspace")
	repoPath := filepath.Join(workspace, "example")
	var reads atomic.Int32
	server, err := web.NewServer(web.ServerOptions{
		Address: testServerAddressConstant,
		LoadRepositories: func(context.Context) web.RepositoryCatalog {
			return web.RepositoryCatalog{LaunchPath: workspace, ExplorerRoot: workspace}
		},
		BrowseDirectories: func(_ context.Context, path string) web.DirectoryListing {
			if path != workspace {
				return web.DirectoryListing{Path: path}
			}
			if reads.Add(1) == 1 {
				return web.DirectoryListing{Error: "temporary folder failure"}
			}
			return web.DirectoryListing{Path: path, Folders: []web.FolderDescriptor{
				{Path: repoPath, Name: "example", Repository: &web.RepositoryDescriptor{ID: "repo", Name: "example", Path: repoPath}},
			}}
		},
		InspectAudit: func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
			return web.AuditInspectionResponse{Roots: request.Roots}
		},
		ApplyAuditChanges: func(_ context.Context, _ web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
			return web.AuditChangeApplyResponse{}
		},
	})
	require.NoError(t, err)
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()
	browserContext := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browserContext, chromedp.Navigate(httpServer.URL)))
	waitForRepositoryTreeState(t, browserContext, []string{"workspace"}, nil, "workspace")
	require.NoError(t, chromedp.Run(browserContext, chromedp.Evaluate("window.dispatchEvent(new Event('online'))", nil)))
	waitForRepositoryTreeState(t, browserContext, []string{"workspace", "example"}, nil, "workspace")
	require.GreaterOrEqual(t, reads.Load(), int32(2))
}

func TestWebInterfaceBrowserRevalidatesConfiguredRootRepository(t *testing.T) {
	fleet := t.TempDir()
	workspace := filepath.Join(fleet, "workspace")
	require.NoError(t, os.Mkdir(workspace, 0o755))
	fixture, _ := newBrowserTestServerWithOptions(t, fleet, []string{workspace},
		func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
			return web.AuditInspectionResponse{Roots: request.Roots}
		}, nil)
	defer fixture.Close()
	var ancestorReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/api/folders" && request.URL.Query().Get("path") == fleet {
			ancestorReads.Add(1)
		}
		fixture.Config.Handler.ServeHTTP(writer, request)
	}))
	defer server.Close()

	const workspaceCheckbox = "[data-repo-tree-checkbox='workspace']"
	browserContext := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browserContext, chromedp.Navigate(server.URL)))
	waitForRepositoryTreeState(t, browserContext, []string{"workspace"}, nil, "workspace")
	count, err := readTextContent(browserContext, repoCountSelectorConstant)
	require.NoError(t, err)
	require.Equal(t, "0", count)
	checkboxExists, err := readSelectorExists(browserContext, workspaceCheckbox)
	require.NoError(t, err)
	require.False(t, checkboxExists)

	createTestRepository(t, workspace)
	require.NoError(t, chromedp.Run(browserContext, chromedp.Evaluate("window.dispatchEvent(new Event('online'))", nil)))
	require.Eventually(t, func() bool {
		count, err := readTextContent(browserContext, repoCountSelectorConstant)
		return err == nil && count == "1"
	}, browserReadyTimeoutConstant, browserReadyPollIntervalConstant, "the configured root did not become a repository")
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Click(workspaceCheckbox, chromedp.ByQuery),
		chromedp.WaitVisible(workspaceCheckbox+`[aria-checked="true"]`, chromedp.ByQuery),
	))

	require.NoError(t, os.Rename(filepath.Join(workspace, ".git"), filepath.Join(t.TempDir(), "git-metadata")))
	require.NoError(t, chromedp.Run(browserContext, chromedp.Evaluate("window.dispatchEvent(new Event('online'))", nil)))
	require.Eventually(t, func() bool {
		count, err := readTextContent(browserContext, repoCountSelectorConstant)
		return err == nil && count == "0"
	}, browserReadyTimeoutConstant, browserReadyPollIntervalConstant, "the configured root is still counted as a repository")
	require.Eventually(t, func() bool {
		exists, err := readSelectorExists(browserContext, workspaceCheckbox)
		return err == nil && !exists
	}, browserReadyTimeoutConstant, browserReadyPollIntervalConstant, "the configured root still has a repository checkbox")
	waitForRepositoryTreeState(t, browserContext, []string{"workspace"}, nil, "workspace")
	waitForAuditRoots(t, browserContext, []string{workspace})
	require.Zero(t, ancestorReads.Load())
}

func TestWebInterfaceBrowserPreservesCheckedRepositoryInOtherConfiguredRoot(t *testing.T) {
	fleet := t.TempDir()
	first := createTestRepository(t, filepath.Join(fleet, "first"))
	second := createTestRepository(t, filepath.Join(fleet, "second"))
	server, _ := newBrowserTestServerWithOptions(t, fleet, []string{first, second},
		func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
			return web.AuditInspectionResponse{Roots: request.Roots}
		}, nil)
	defer server.Close()

	const firstCheckbox = "[data-repo-tree-checkbox='first']"
	const secondCheckbox = "[data-repo-tree-checkbox='second']"
	browserContext := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Navigate(server.URL),
		chromedp.Click(firstCheckbox, chromedp.ByQuery),
		chromedp.Click(secondCheckbox, chromedp.ByQuery),
	))
	waitForAuditRoots(t, browserContext, []string{first, second})

	require.NoError(t, os.Rename(filepath.Join(first, ".git"), filepath.Join(t.TempDir(), "git-metadata")))
	require.NoError(t, chromedp.Run(browserContext, chromedp.Evaluate("window.dispatchEvent(new Event('online'))", nil)))
	require.Eventually(t, func() bool {
		exists, err := readSelectorExists(browserContext, firstCheckbox)
		return err == nil && !exists
	}, browserReadyTimeoutConstant, browserReadyPollIntervalConstant, "the removed repository still has a checkbox")
	waitForAuditRoots(t, browserContext, []string{second})
	require.NoError(t, chromedp.Run(browserContext, chromedp.WaitVisible(secondCheckbox+`[aria-checked="true"]`, chromedp.ByQuery)))
}

func TestWebInterfaceBrowserPrunesDeletedFolderDescendants(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "workspace")
	folder := filepath.Join(workspace, "unused")
	repository := web.RepositoryDescriptor{ID: "example", Name: "example", Path: filepath.Join(folder, "example")}
	var deleted atomic.Bool
	server, err := web.NewServer(web.ServerOptions{
		Address: testServerAddressConstant,
		LoadRepositories: func(context.Context) web.RepositoryCatalog {
			return web.RepositoryCatalog{
				LaunchPath: workspace, ExplorerRoot: workspace, Repositories: []web.RepositoryDescriptor{repository},
			}
		},
		BrowseDirectories: func(_ context.Context, path string) web.DirectoryListing {
			listing := web.DirectoryListing{Path: path}
			if !deleted.Load() && path == workspace {
				listing.Folders = []web.FolderDescriptor{{Path: folder, Name: "unused"}}
			} else if !deleted.Load() && path == folder {
				listing.Folders = []web.FolderDescriptor{{Path: repository.Path, Name: repository.Name, Repository: &repository}}
			}
			return listing
		},
		InspectAudit: func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
			response := web.AuditInspectionResponse{Roots: request.Roots}
			if !deleted.Load() {
				response.Rows = []web.AuditInspectionRow{{Path: folder, FolderName: "unused", AvailableActions: []web.AuditChangeKind{web.AuditChangeKindDeleteFolder}}}
			}
			return response
		},
		ApplyAuditChanges: func(_ context.Context, request web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
			deleted.Store(true)
			return auditLifecycleResult(request, "succeeded")
		},
	})
	require.NoError(t, err)
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()
	browserContext := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browserContext, chromedp.Navigate(httpServer.URL)))
	waitForRepositoryTreeState(t, browserContext, []string{"workspace", "unused"}, nil, "workspace")
	startAuditLifecycleInspection(t, browserContext)
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Click(auditQueueDeleteSelectorConstant, chromedp.ByQuery),
		setCheckboxValue("[data-queue-confirm-delete]", true),
		chromedp.Click(auditQueueApplySelectorConstant, chromedp.ByQuery),
	))
	waitAuditLifecycleStatus(t, browserContext, "succeeded")
	waitForRepositoryTreeState(t, browserContext, []string{"workspace"}, []string{"unused", "example"}, "workspace")
}

func TestWebInterfaceBrowserKeyboardSelectsRepositoryScope(t *testing.T) {
	expected := createTestRepository(t, filepath.Join(t.TempDir(), "workspace", "example"))
	server, _ := newBrowserTestServer(t, expected)
	defer server.Close()
	browserContext := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browserContext, chromedp.Navigate(server.URL)))
	waitForRepositoryTreeState(t, browserContext, []string{"workspace", "example"}, nil, "example")

	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Focus(repoTreeSelectorConstant, chromedp.ByQuery),
		chromedp.KeyEvent(" "),
	))
	require.Eventually(t, func() bool {
		text, err := readTextContent(browserContext, auditSelectionBadgeSelectorConstant)
		return err == nil && text == "Checked repo"
	}, 4*time.Second, 50*time.Millisecond)
}

func TestWebInterfaceBrowserPreservesServerPathIdentity(t *testing.T) {
	browserContext, _ := openAuditLifecycleFixture(t, nil, nil)
	var observed struct {
		Root      string
		Within    bool
		Segments  []string
		DriveRoot string
	}
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Evaluate("import('/assets/shared.js').then(paths => { window.pathProbe = { root: paths.normalizeRepositoryTreePath('/'), within: paths.repositoryTreePathWithin('/', '/fleet'), segments: paths.splitRepositoryTreePath('/fleet / project'), driveRoot: paths.parentDirectoryPath('C:/project') }; })", nil),
		chromedp.Poll("Boolean(window.pathProbe)", nil),
		chromedp.Evaluate("window.pathProbe", &observed),
	))
	require.Equal(t, "/", observed.Root)
	require.True(t, observed.Within)
	require.Equal(t, []string{"fleet ", " project"}, observed.Segments)
	require.Equal(t, "C:/", observed.DriveRoot)
}

func TestWebInterfaceBrowserKeepsActionsVisibleAtNarrowWidth(t *testing.T) {
	browserContext, _ := openAuditLifecycleFixture(t, nil, nil)
	require.NoError(t, chromedp.Run(browserContext, chromedp.EmulateViewport(390, 900)))
	startAuditLifecycleInspection(t, browserContext)

	var fitsViewport bool
	require.NoError(t, chromedp.Run(browserContext, chromedp.Evaluate(
		"(() => { const action = document.querySelector('[data-audit-action=rename_folder]'); const rect = action.getBoundingClientRect(); return rect.width >= 120 && rect.left >= 0 && rect.right <= innerWidth + 1; })()",
		&fitsViewport,
	)))
	require.True(t, fitsViewport, "the row action must be readable within the narrow viewport")
}

func TestWebInterfaceBrowserRetainsQueueOptionFocus(t *testing.T) {
	browserContext, _ := openAuditLifecycleFixture(t, nil, nil)
	startAuditLifecycleInspection(t, browserContext)
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Click(auditQueueRenameSelectorConstant, chromedp.ByQuery),
		chromedp.Focus(auditQueueIncludeOwnerSelectorConstant, chromedp.ByQuery),
		chromedp.Evaluate("window.focusedQueueOption = document.activeElement", nil),
		chromedp.KeyEvent(" "),
	))
	var focused bool
	require.NoError(t, chromedp.Run(browserContext, chromedp.Evaluate(
		"document.activeElement === window.focusedQueueOption", &focused,
	)))
	require.True(t, focused)
	requireAuditLifecycleDraft(t, browserContext, true)
}

func TestWebInterfaceBrowserUsesServerActionOffers(t *testing.T) {
	browserContext, _ := openAuditLifecycleFixture(t, nil, nil)
	startAuditLifecycleInspection(t, browserContext)
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.WaitVisible(auditQueueRenameSelectorConstant, chromedp.ByQuery),
		chromedp.Evaluate(`(() => {
			const fetchRequest = window.fetch.bind(window);
			window.fetch = async (url, options) => {
				const response = await fetchRequest(url, options);
				if (url !== '/api/audit/inspections') return response;
				const payload = await response.json();
				payload.rows[0].available_actions = [];
				return Response.json(payload);
			};
			window.dispatchEvent(new Event('online'));
		})()`, nil),
	))
	startAuditLifecycleInspection(t, browserContext)
	exists, err := readSelectorExists(browserContext, auditQueueRenameSelectorConstant)
	require.NoError(t, err)
	require.False(t, exists, "use the server's offers for the current findings")
}

func TestWebInterfaceBrowserClearsFilterWhenItsValueDisappears(t *testing.T) {
	var applied atomic.Bool
	browserContext, _ := openAuditLifecycleFixture(t, func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
		response := auditLifecycleFindings(request)
		if applied.Load() {
			response.Rows[0].NameMatches = "yes"
		}
		second := response.Rows[0]
		second.Path = filepath.Join(request.Roots[0], "other")
		second.NameMatches = "yes"
		response.Rows = append(response.Rows, second)
		return response
	}, func(_ context.Context, request web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
		applied.Store(true)
		return auditLifecycleResult(request, "succeeded")
	})
	startAuditLifecycleInspection(t, browserContext)
	require.NoError(t, chromedp.Run(browserContext,
		setControlValue(auditNameMatchesFilterSelectorConstant, "no"),
		chromedp.Click(auditQueueRenameSelectorConstant, chromedp.ByQuery),
		chromedp.Click(auditQueueApplySelectorConstant, chromedp.ByQuery),
	))
	waitAuditLifecycleStatus(t, browserContext, "succeeded")
	require.Eventually(t, func() bool {
		summary, err := readTextContent(browserContext, auditResultsSummarySelectorConstant)
		return err == nil && summary == "2 rows"
	}, 4*time.Second, 50*time.Millisecond)
}
