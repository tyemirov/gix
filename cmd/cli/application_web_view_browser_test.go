package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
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
		if request.URL.Path == "/api/repos" && requests.Add(1) == 2 {
			http.Error(writer, "catalog temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		fixture.Config.Handler.ServeHTTP(writer, request)
	}))
	defer server.Close()

	browserContext := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Navigate(server.URL),
		chromedp.WaitReady(`#repo-tree-status[data-state="ready"]`, chromedp.ByQuery),
		chromedp.Evaluate("window.dispatchEvent(new Event('online'))", nil),
		chromedp.WaitVisible(`#repo-tree-status[data-state="failed"]`, chromedp.ByQuery),
	))
	waitForAuditRoots(t, browserContext, []string{path})
	waitForRepositoryTreeState(t, browserContext, []string{"workspace", "example"}, nil, "example")
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Evaluate("window.dispatchEvent(new Event('online'))", nil),
		chromedp.WaitReady(`#repo-tree-status[data-state="ready"]`, chromedp.ByQuery),
	))
	require.EqualValues(t, 3, requests.Load())
	startAuditLifecycleInspection(t, browserContext)
	waitForRepositoryTreeState(t, browserContext, []string{"workspace", "example"}, nil, "example")
}

func TestWebInterfaceBrowserUsesConfiguredScopeWhileCatalogIsLoading(t *testing.T) {
	fleet := t.TempDir()
	workspace := filepath.Join(fleet, "workspace")
	repository := createTestRepository(t, filepath.Join(workspace, "example"))
	createTestRepository(t, filepath.Join(workspace, "group", "deep"))
	stale := createTestRepository(t, filepath.Join(workspace, "stale"))
	fixture, _ := newBrowserTestServerWithOptions(t, fleet, []string{workspace},
		func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
			return web.AuditInspectionResponse{Roots: request.Roots}
		}, nil)
	t.Cleanup(fixture.Close)
	require.NoError(t, os.Rename(filepath.Join(stale, ".git"), filepath.Join(t.TempDir(), "git-metadata")))
	server, finishCatalog := delayBrowserTestEndpoint(t, fixture, "/api/repos")

	browserContext := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browserContext, chromedp.Navigate(server.URL)))
	waitForRepositoryTreeState(t, browserContext, []string{"workspace", "example"}, []string{"deep"}, "workspace")
	waitForAuditRoots(t, browserContext, []string{workspace})
	require.NoError(t, chromedp.Run(browserContext, clickRepositoryTreeCheckbox("example")))
	waitForAuditRoots(t, browserContext, []string{repository})
	require.NoError(t, chromedp.Run(browserContext, setControlValue(repoFilterSelectorConstant, "deep")))

	finishCatalog()
	require.Eventually(t, func() bool {
		count, err := readTextContent(browserContext, repoCountSelectorConstant)
		return err == nil && count == "2"
	}, browserReadyTimeoutConstant, browserReadyPollIntervalConstant, "the full catalog did not add the nested repository")
	waitForRepositoryTreeState(t, browserContext, []string{"deep"}, []string{"example"}, "")
	waitForAuditRoots(t, browserContext, []string{repository})
	require.NoError(t, chromedp.Run(browserContext, setControlValue(repoFilterSelectorConstant, "")))
	waitForRepositoryTreeState(t, browserContext, []string{"example"}, []string{"stale"}, "workspace")
}

func TestWebInterfaceBrowserKeepsCheckedScopeOrderAcrossStartupResponses(t *testing.T) {
	for _, endpoint := range []string{"/api/repos", "/api/folders"} {
		t.Run(endpoint, func(t *testing.T) {
			fleet := t.TempDir()
			current := createTestRepository(t, filepath.Join(fleet, "z-current"))
			sibling := createTestRepository(t, filepath.Join(fleet, "a-sibling"))
			fixture, _ := newBrowserTestServerWithInspector(t, current,
				func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
					return web.AuditInspectionResponse{Roots: request.Roots}
				})
			t.Cleanup(fixture.Close)
			server, finish := delayBrowserTestEndpoint(t, fixture, endpoint)

			browserContext := newBrowserTestContext(t)
			require.NoError(t, chromedp.Run(browserContext, chromedp.Navigate(server.URL)))
			if endpoint == "/api/folders" {
				waitForRepositoryTreeState(t, browserContext, []string{"z-current"}, []string{"a-sibling"}, "z-current")
				require.NoError(t, chromedp.Run(browserContext, chromedp.WaitVisible("[data-repo-tree-checkbox='z-current']", chromedp.ByQuery)))
				finish()
			}
			waitForRepositoryTreeState(t, browserContext, []string{"a-sibling", "z-current"}, nil, "z-current")
			require.NoError(t, chromedp.Run(browserContext, clickRepositoryTreeCheckbox("a-sibling"), clickRepositoryTreeCheckbox("z-current")))
			assertCheckedOrder := func() {
				value, err := readValue(browserContext, auditRootsInputSelectorConstant)
				require.NoError(t, err)
				require.Equal(t, canonicalizeArgumentPaths(t, []string{current, sibling}), canonicalizeArgumentPaths(t, splitAuditRootsValue(value)))
			}
			assertCheckedOrder()
			finish()
			require.NoError(t, chromedp.Run(browserContext, chromedp.WaitReady(`#repo-tree-status[data-state="ready"]`, chromedp.ByQuery)))
			assertCheckedOrder()
		})
	}
}

func TestWebInterfaceBrowserRetriedCatalogReconcilesCollapsedFolder(t *testing.T) {
	fleet := t.TempDir()
	workspace := filepath.Join(fleet, "workspace")
	group := filepath.Join(workspace, "group")
	base := createTestRepository(t, filepath.Join(group, "base"))
	removed := createTestRepository(t, filepath.Join(group, "removed"))
	fixture, _ := newBrowserTestServerWithOptions(t, fleet, []string{workspace},
		func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
			return web.AuditInspectionResponse{Roots: request.Roots}
		}, nil)
	defer fixture.Close()
	application := NewApplication()
	var catalogs, groupReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/api/repos" {
			catalog := web.RepositoryCatalog{Error: "temporary scan failure"}
			if catalogs.Add(1) > 1 {
				catalog = application.repositoryCatalog(request.Context(), []string{workspace})
			}
			writer.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(writer).Encode(catalog)
			return
		}
		if request.URL.Path == "/api/folders" && request.URL.Query().Get("path") == group {
			groupReads.Add(1)
		}
		fixture.Config.Handler.ServeHTTP(writer, request)
	}))
	defer server.Close()

	browserContext := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Navigate(server.URL),
		chromedp.WaitVisible(`#repo-tree-status[data-state="failed"]`, chromedp.ByQuery),
	))
	waitForRepositoryTreeState(t, browserContext, []string{"group"}, []string{"base"}, "workspace")
	require.NoError(t, chromedp.Run(browserContext, chromedp.Click("[data-repo-tree-node='group']", chromedp.ByQuery)))
	waitForRepositoryTreeState(t, browserContext, []string{"base", "removed"}, nil, "group")
	require.NoError(t, chromedp.Run(browserContext, clickRepositoryTreeCheckbox("removed")))
	waitForAuditRoots(t, browserContext, []string{removed})
	require.NoError(t, chromedp.Run(browserContext, clickRepositoryTreeExpander("group")))
	waitForRepositoryTreeState(t, browserContext, []string{"group"}, []string{"base"}, "group")
	require.NoError(t, chromedp.Run(browserContext, chromedp.Click("[data-repo-tree-node='workspace']", chromedp.ByQuery)))
	waitForRepositoryTreeState(t, browserContext, []string{"group"}, []string{"base"}, "workspace")
	readsBeforeReconnect := groupReads.Load()
	require.Positive(t, readsBeforeReconnect)

	createTestRepository(t, filepath.Join(group, "fresh"))
	createTestBranch(t, base, "topic-update")
	require.NoError(t, os.Rename(filepath.Join(removed, ".git"), filepath.Join(t.TempDir(), "git-metadata")))
	require.NoError(t, chromedp.Run(browserContext, chromedp.Evaluate("window.dispatchEvent(new Event('online'))", nil)))
	waitForAuditRoots(t, browserContext, []string{workspace})
	require.Equal(t, readsBeforeReconnect, groupReads.Load())
	count, err := readTextContent(browserContext, repoCountSelectorConstant)
	require.NoError(t, err)
	require.Equal(t, "2", count)
	require.NoError(t, chromedp.Run(browserContext,
		setControlValue(repoFilterSelectorConstant, "removed"),
		chromedp.Poll(`document.querySelector("#repo-tree").textContent.includes("No repositories match the current filter.")`, nil),
	))
	require.NoError(t, chromedp.Run(browserContext, setControlValue(repoFilterSelectorConstant, "topic-update")))
	waitForRepositoryTreeState(t, browserContext, []string{"base"}, []string{"removed"}, "")
	require.NoError(t, chromedp.Run(browserContext, setControlValue(repoFilterSelectorConstant, "fresh")))
	waitForRepositoryTreeState(t, browserContext, []string{"fresh"}, []string{"removed"}, "")
}

func TestWebInterfaceBrowserRefreshesSuccessfulCatalogForCollapsedCheckouts(t *testing.T) {
	fleet := canonicalPath(t, t.TempDir())
	workspace := filepath.Join(fleet, "workspace")
	group := filepath.Join(workspace, "group")
	base := createTestRepository(t, filepath.Join(group, "base"))
	removed := createTestRepository(t, filepath.Join(group, "removed"))
	outside := createTestRepository(t, filepath.Join(fleet, "outside"))
	createTestBranch(t, outside, "catalog-review")
	fixture, _ := newBrowserTestServerWithOptions(t, fleet, []string{workspace}, nil, nil)
	defer fixture.Close()
	application := NewApplication()
	var catalogs, groupReads atomic.Int32
	releaseRefresh := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/api/repos" {
			if catalogs.Add(1) == 2 {
				select {
				case <-releaseRefresh:
				case <-request.Context().Done():
					return
				}
			}
			writer.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(writer).Encode(application.repositoryCatalog(request.Context(), []string{workspace}))
			return
		}
		if request.URL.Path == "/api/folders" && request.URL.Query().Get("path") == group {
			groupReads.Add(1)
		}
		fixture.Config.Handler.ServeHTTP(writer, request)
	}))
	defer server.Close()
	defer closeIfUnsignaled(releaseRefresh)

	browser := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browser, chromedp.Navigate(server.URL)))
	waitForRepositoryTreeState(t, browser, []string{"group"}, []string{"base", "removed", "outside"}, "workspace")
	require.NoError(t, chromedp.Run(browser,
		chromedp.WaitReady(`#repo-tree-status[data-state="ready"]`, chromedp.ByQuery),
		chromedp.Click(`[data-repo-tree-node="group"]`, chromedp.ByQuery),
	))
	waitForRepositoryTreeState(t, browser, []string{"base", "removed"}, nil, "group")
	require.NoError(t, chromedp.Run(browser,
		clickRepositoryTreeCheckbox("base"),
		clickRepositoryTreeCheckbox("removed"),
		clickRepositoryTreeExpander("group"),
		chromedp.Click(`[data-repo-tree-node="workspace"]`, chromedp.ByQuery),
		setControlValue(repoFilterSelectorConstant, "catalog-review"),
	))
	waitForAuditRoots(t, browser, []string{base, removed})
	waitForRepositoryTreeState(t, browser, nil, []string{"base", "removed", "outside"}, "")
	require.EqualValues(t, 1, catalogs.Load(), "workspace startup must load one catalog")
	readsBeforeRefresh := groupReads.Load()

	createTestBranch(t, base, "catalog-review")
	fresh := createTestRepository(t, filepath.Join(group, "fresh"))
	createTestBranch(t, fresh, "catalog-review")
	require.NoError(t, os.Rename(filepath.Join(removed, ".git"), filepath.Join(t.TempDir(), "git-metadata")))
	require.NoError(t, chromedp.Run(browser, chromedp.Evaluate("window.dispatchEvent(new Event('online'))", nil)))
	require.Eventually(t, func() bool { return catalogs.Load() == 2 }, 4*time.Second, 50*time.Millisecond,
		"reconnection did not start a new catalog request")
	waitForAuditRoots(t, browser, []string{base, removed})
	require.Equal(t, readsBeforeRefresh, groupReads.Load(), "a collapsed folder must not need a directory read")
	close(releaseRefresh)

	waitForAuditRoots(t, browser, []string{base})
	waitForRepositoryTreeState(t, browser, []string{"base", "fresh"}, []string{"removed", "outside"}, "")
	require.NoError(t, chromedp.Run(browser,
		chromedp.WaitVisible(`[data-repo-tree-checkbox="base"][aria-checked="true"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`[data-repo-tree-checkbox="fresh"][aria-checked="false"]`, chromedp.ByQuery),
	))
	require.EqualValues(t, 2, catalogs.Load(), "reconnection must load one fresh catalog")
}

func TestWebInterfaceBrowserSupersedesCatalogAndKeepsFreshDirectoryChecks(t *testing.T) {
	workspace := canonicalPath(t, t.TempDir())
	kept := createTestRepository(t, filepath.Join(workspace, "kept"))
	added := filepath.Join(workspace, "group", "catalog-entry")
	fixture, initial := newBrowserTestServerWithOptions(t, workspace, []string{workspace}, nil, nil)
	defer fixture.Close()
	var catalogs atomic.Int32
	var holdDirectory atomic.Bool
	staleStarted := make(chan struct{})
	staleCanceled := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/api/repos" {
			switch catalogs.Add(1) {
			case 2:
				close(staleStarted)
				select {
				case <-request.Context().Done():
					close(staleCanceled)
				case <-release:
				}
				return
			case 3:
				// Give the later catalog an omission that the current directory can resolve.
				catalog := web.RepositoryCatalog{RepositoryScope: initial.RepositoryScope,
					Repositories: []web.RepositoryDescriptor{{ID: "catalog-entry", Name: "catalog-entry", Path: added}}}
				writer.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(writer).Encode(catalog)
				return
			}
		}
		if request.URL.Path == "/api/folders" && request.URL.Query().Get("path") == workspace && holdDirectory.Load() {
			select {
			case <-release:
			case <-request.Context().Done():
				return
			}
		}
		fixture.Config.Handler.ServeHTTP(writer, request)
	}))
	defer server.Close()
	defer closeIfUnsignaled(release)

	browser := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browser, chromedp.Navigate(server.URL)))
	waitForRepositoryTreeState(t, browser, []string{"kept"}, nil, "")
	require.NoError(t, chromedp.Run(browser,
		chromedp.WaitReady(`#repo-tree-status[data-state="ready"]`, chromedp.ByQuery),
		clickRepositoryTreeCheckbox("kept"),
		chromedp.Evaluate("document.dispatchEvent(new Event('visibilitychange'))", nil),
	))
	select {
	case <-staleStarted:
	case <-time.After(4 * time.Second):
		t.Fatal("returning to the browser did not start a catalog request")
	}
	createTestRepository(t, added)
	createTestBranch(t, kept, "fresh-directory")
	holdDirectory.Store(true)
	require.NoError(t, chromedp.Run(browser, chromedp.Evaluate("window.dispatchEvent(new Event('online'))", nil)))
	select {
	case <-staleCanceled:
	case <-time.After(4 * time.Second):
		t.Fatal("reconnection did not cancel the previous catalog request")
	}

	waitForRepositoryTreeState(t, browser, []string{"kept", "group"}, nil, "")
	require.Eventually(t, func() bool {
		count, err := readTextContent(browser, repoCountSelectorConstant)
		return err == nil && count == "2"
	}, browserReadyTimeoutConstant, browserReadyPollIntervalConstant, "catalog additions should render before the directory read completes")
	require.NoError(t, chromedp.Run(browser,
		chromedp.WaitVisible(`[data-repo-tree-checkbox="kept"][aria-checked="true"]`, chromedp.ByQuery),
	))
	waitForAuditRoots(t, browser, []string{kept})
	close(release)

	require.NoError(t, chromedp.Run(browser, chromedp.WaitReady(`#repo-tree-status[data-state="ready"]`, chromedp.ByQuery)))
	const keptBranch = `.wb-row:has([data-repo-tree-node="kept"]) .repo-row-branch`
	require.Eventually(t, func() bool {
		branch, err := readTextContent(browser, keptBranch)
		return err == nil && branch == "fresh-directory"
	}, browserReadyTimeoutConstant, browserReadyPollIntervalConstant)
	waitForAuditRoots(t, browser, []string{kept})
	require.EqualValues(t, 3, catalogs.Load())
}

func TestWebInterfaceBrowserShowsCurrentRepositoryWithExternalGitMetadata(t *testing.T) {
	repositoryPath := createTestRepository(t, filepath.Join(t.TempDir(), "workspace", "example"))
	metadataPath := filepath.Join(t.TempDir(), "metadata")
	require.NoError(t, os.Rename(filepath.Join(repositoryPath, ".git"), metadataPath))
	t.Setenv("GIT_DIR", metadataPath)
	t.Setenv("GIT_WORK_TREE", repositoryPath)
	server, _ := newBrowserTestServerWithInspector(t, repositoryPath,
		func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
			return web.AuditInspectionResponse{Roots: request.Roots}
		})
	defer server.Close()

	browserContext := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Navigate(server.URL),
		chromedp.WaitVisible("[data-repo-tree-checkbox='example']", chromedp.ByQuery),
		chromedp.Poll(`(() => {
			const paths = performance.getEntriesByType("resource").map((entry) => new URL(entry.name).pathname);
			return paths.includes("/api/repos") && paths.includes("/api/folders");
		})()`, nil),
	))
	waitForAuditRoots(t, browserContext, []string{repositoryPath})
}

func delayBrowserTestEndpoint(t *testing.T, fixture *httptest.Server, endpoint string) (*httptest.Server, context.CancelFunc) {
	t.Helper()
	mayFinish, finish := context.WithCancel(context.Background())
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == endpoint {
			select {
			case <-mayFinish.Done():
			case <-request.Context().Done():
				return
			}
		}
		fixture.Config.Handler.ServeHTTP(writer, request)
	}))
	t.Cleanup(server.Close)
	t.Cleanup(finish)
	return server, finish
}

func TestWebInterfaceBrowserRendersCatalogBeforeFolderReadsFinish(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "workspace")
	scope := web.RepositoryScope{LaunchPath: workspace, ExplorerRoot: workspace}
	repository := web.RepositoryDescriptor{
		ID: "repo", Name: "example", Path: filepath.Join(workspace, "example"),
	}
	folderReads := make(chan struct{}, 1)
	finishFolderReads := make(chan struct{})
	server, err := web.NewServer(web.ServerOptions{
		Address: testServerAddressConstant,
		LoadRepositoryScope: func(context.Context) (web.RepositoryScope, error) {
			return scope, nil
		},
		LoadRepositories: func(context.Context) web.RepositoryCatalog {
			return web.RepositoryCatalog{
				RepositoryScope: scope, Repositories: []web.RepositoryDescriptor{repository},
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
	workspace := t.TempDir()
	catalogStarted := make(chan struct{}, 1)
	catalogCanceled := make(chan struct{}, 1)
	server, err := web.NewServer(web.ServerOptions{
		Address: testServerAddressConstant,
		LoadRepositoryScope: func(context.Context) (web.RepositoryScope, error) {
			return web.RepositoryScope{LaunchPath: workspace, ExplorerRoot: workspace}, nil
		},
		LoadRepositories: func(ctx context.Context) web.RepositoryCatalog {
			catalogStarted <- struct{}{}
			<-ctx.Done()
			catalogCanceled <- struct{}{}
			return web.RepositoryCatalog{}
		},
		BrowseDirectories: func(_ context.Context, path string) web.DirectoryListing {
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
	scope := web.RepositoryScope{LaunchPath: workspace, ExplorerRoot: workspace}
	repoPath := filepath.Join(workspace, "example")
	var reads atomic.Int32
	server, err := web.NewServer(web.ServerOptions{
		Address: testServerAddressConstant,
		LoadRepositoryScope: func(context.Context) (web.RepositoryScope, error) {
			return scope, nil
		},
		LoadRepositories: func(context.Context) web.RepositoryCatalog {
			return web.RepositoryCatalog{RepositoryScope: scope}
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
	require.NoError(t, chromedp.Run(browserContext, chromedp.WaitVisible(`#repo-tree-status[data-state="failed"]`, chromedp.ByQuery)))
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
	scope := web.RepositoryScope{LaunchPath: workspace, ExplorerRoot: workspace}
	folder := filepath.Join(workspace, "unused")
	checkout := createTestRepository(t, filepath.Join(folder, "example"))
	repository := web.RepositoryDescriptor{ID: "example", Name: "example", Path: checkout}
	var deleted atomic.Bool
	server, err := web.NewServer(web.ServerOptions{
		Address: testServerAddressConstant,
		LoadRepositoryScope: func(context.Context) (web.RepositoryScope, error) {
			return scope, nil
		},
		LoadRepositories: func(context.Context) web.RepositoryCatalog {
			return web.RepositoryCatalog{
				RepositoryScope: scope, Repositories: []web.RepositoryDescriptor{repository},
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
		ApplyAuditChanges: func(ctx context.Context, request web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
			if err := request.Changes[0].DeleteFolder(ctx); err != nil {
				t.Error(err)
				return auditLifecycleResult(request, "failed")
			}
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
	require.NoDirExists(t, folder)
	waitForRepositoryTreeState(t, browserContext, []string{"workspace"}, []string{"unused", "example"}, "workspace")
}

func TestWebInterfaceBrowserKeyboardSelectsRepositoryScope(t *testing.T) {
	expected := createTestRepository(t, filepath.Join(t.TempDir(), "workspace", "example"))
	runGitCommand(t, expected, "checkout", "--detach")
	server, _ := newBrowserTestServer(t, expected)
	defer server.Close()
	browserContext := newBrowserTestContext(t)
	require.NoError(t, chromedp.Run(browserContext, chromedp.Navigate(server.URL)))
	waitForRepositoryTreeState(t, browserContext, []string{"workspace", "example"}, nil, "example")

	require.NoError(t, chromedp.Run(browserContext,
		chromedp.Focus(repoTreeSelectorConstant, chromedp.ByQuery),
		chromedp.KeyEvent(kb.Enter),
		chromedp.WaitVisible("#checkout-details", chromedp.ByQuery),
		chromedp.KeyEvent(" "),
	))
	require.Eventually(t, func() bool {
		text, err := readTextContent(browserContext, "#checked-count")
		return err == nil && text == "1 checked"
	}, 4*time.Second, 50*time.Millisecond)
	path, err := readTextContent(browserContext, "#checkout-path")
	require.NoError(t, err)
	assertTextContainsPath(t, path, expected)
	branch, err := readTextContent(browserContext, "#checkout-branch")
	require.NoError(t, err)
	require.Equal(t, "Detached HEAD", branch)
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
