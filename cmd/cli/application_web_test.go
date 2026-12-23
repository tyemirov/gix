package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tyemirov/gix/internal/githubauth"
	"github.com/tyemirov/gix/internal/llmclient"
	"github.com/tyemirov/gix/internal/repos/shared"
	"github.com/tyemirov/gix/internal/web"
	"github.com/tyemirov/gix/internal/workflow"
	"github.com/tyemirov/utils/llm"
)

func TestExecuteWithOptionsVersionFlagWritesToProvidedOutput(t *testing.T) {
	application := NewApplication()
	configureApplicationWithTestConfig(t, application)
	application.versionResolver = func(context.Context) string {
		return "v9.9.9"
	}

	exitCode := -1
	application.exitFunction = func(code int) {
		exitCode = code
	}

	var standardOutput bytes.Buffer
	var standardError bytes.Buffer
	executionError := application.ExecuteWithOptions(ExecutionOptions{
		Arguments:      []string{"--version"},
		Context:        context.Background(),
		StandardOutput: &standardOutput,
		StandardError:  &standardError,
		ExitOnVersion:  false,
	})

	require.NoError(t, executionError)
	require.Equal(t, "gix version: v9.9.9\n", standardOutput.String())
	require.Empty(t, standardError.String())
	require.Equal(t, -1, exitCode)
}

func TestExecuteWithOptionsLaunchesWebRunnerWithDefaultPort(t *testing.T) {
	application := NewApplication()
	configureApplicationWithTestConfig(t, application)

	capturedAddress := ""
	listenerReady := false
	application.webRunner = func(executionContext context.Context, options web.ServerOptions) error {
		capturedAddress = options.Address
		require.NotNil(t, options.BrowseDirectories)
		require.NotNil(t, options.InspectAudit)
		require.NotNil(t, options.ApplyAuditChanges)
		require.NotNil(t, executionContext)
		resolvedToken, tokenAvailable := githubauth.ResolveToken(executionContext, nil)
		require.True(t, tokenAvailable)
		require.Equal(t, "test-github-key", resolvedToken)
		require.False(t, listenerReady)
		return options.OnListening(nil)
	}

	var standardOutput bytes.Buffer
	executionError := application.ExecuteWithOptions(ExecutionOptions{
		Arguments:      []string{"web"},
		Context:        context.Background(),
		StandardOutput: &standardOutput,
		ExitOnVersion:  false,
		WebListenerReady: func() {
			listenerReady = true
		},
	})

	require.NoError(t, executionError)
	require.Equal(t, "127.0.0.1:8080", capturedAddress)
	require.True(t, listenerReady)
	require.Contains(t, standardOutput.String(), "http://127.0.0.1:8080")
}

func TestExecuteWithOptionsLaunchesWebRunnerWithExplicitPort(t *testing.T) {
	application := NewApplication()
	configureApplicationWithTestConfig(t, application)

	capturedAddress := ""
	application.webRunner = func(_ context.Context, options web.ServerOptions) error {
		capturedAddress = options.Address
		return nil
	}

	executionError := application.ExecuteWithOptions(ExecutionOptions{
		Arguments:     []string{"web", "--port", "18080"},
		Context:       context.Background(),
		ExitOnVersion: false,
	})

	require.NoError(t, executionError)
	require.Equal(t, "127.0.0.1:18080", capturedAddress)
}

func TestExecuteWithOptionsRejectsWebPositionalPort(t *testing.T) {
	application := NewApplication()

	executionError := application.ExecuteWithOptions(ExecutionOptions{
		Arguments:     []string{"web", "18080", "--config", filepath.Join(t.TempDir(), "missing.yml")},
		Context:       context.Background(),
		ExitOnVersion: false,
	})

	require.EqualError(t, executionError, `unknown command "18080" for "gix web"`)
}

func TestExecuteWithOptionsLaunchesWebRunnerWithBindAndPortFlags(t *testing.T) {
	application := NewApplication()
	configureApplicationWithTestConfig(t, application)

	capturedAddress := ""
	application.webRunner = func(_ context.Context, options web.ServerOptions) error {
		capturedAddress = options.Address
		return options.OnListening(nil)
	}

	var standardOutput bytes.Buffer
	executionError := application.ExecuteWithOptions(ExecutionOptions{
		Arguments:      []string{"web", "--bind", "0.0.0.0", "--port", "8081"},
		Context:        context.Background(),
		StandardOutput: &standardOutput,
		ExitOnVersion:  false,
	})

	require.NoError(t, executionError)
	require.Equal(t, "0.0.0.0:8081", capturedAddress)
	require.Contains(t, standardOutput.String(), "http://0.0.0.0:8081")
}

func TestParseWebAuditDirtyFileEntries(t *testing.T) {
	require.Equal(t, []web.AuditDirtyFileEntry{
		{Status: "M", File: "README.md"},
		{Status: "AM", File: "internal/web/ui/assets/app.js"},
		{Status: "??", File: "notes.txt"},
		{Status: "R", File: "old/name.txt -> new/name.txt"},
	}, parseWebAuditDirtyFileEntries([]string{
		"M README.md",
		"AM internal/web/ui/assets/app.js",
		"?? notes.txt",
		"R  old/name.txt -> new/name.txt",
		"",
	}))
}

func TestExecuteWithOptionsLaunchesWebRunnerWithExplicitRoots(t *testing.T) {
	rootPath := t.TempDir()
	targetRootPath := filepath.Join(rootPath, "fleet")
	firstRepositoryPath := createTestRepository(t, filepath.Join(targetRootPath, "alpha"))
	secondRepositoryPath := createTestRepository(t, filepath.Join(targetRootPath, "nested", "beta"))
	createTestRepository(t, filepath.Join(rootPath, "outside", "ignored"))

	capturedCatalog := web.RepositoryCatalog{}
	withWorkingDirectory(t, rootPath, func() {
		application := NewApplication()
		configureApplicationWithTestConfig(t, application)
		application.webRunner = func(executionContext context.Context, options web.ServerOptions) error {
			capturedCatalog = options.LoadRepositories(executionContext)
			return nil
		}

		executionError := application.ExecuteWithOptions(ExecutionOptions{
			Arguments:     []string{"web", "--roots", targetRootPath},
			Context:       context.Background(),
			ExitOnVersion: false,
		})

		require.NoError(t, executionError)
	})

	require.Equal(t, webLaunchModeConfiguredRootsConstant, capturedCatalog.LaunchMode)
	require.Equal(t, canonicalPath(t, targetRootPath), canonicalPath(t, capturedCatalog.LaunchPath))
	require.Len(t, capturedCatalog.LaunchRoots, 1)
	require.Equal(t, []string{canonicalPath(t, targetRootPath)}, []string{canonicalPath(t, capturedCatalog.LaunchRoots[0])})
	require.Equal(t, canonicalPath(t, targetRootPath), canonicalPath(t, capturedCatalog.ExplorerRoot))
	require.Len(t, capturedCatalog.Repositories, 2)
	require.Equal(t, canonicalPath(t, firstRepositoryPath), canonicalPath(t, capturedCatalog.Repositories[0].Path))
	require.Equal(t, canonicalPath(t, secondRepositoryPath), canonicalPath(t, capturedCatalog.Repositories[1].Path))
}

func TestExecuteWithOptionsLaunchesWebRunnerWithRelativeExplicitRoots(t *testing.T) {
	rootPath := t.TempDir()
	targetRootPath := filepath.Join(rootPath, "fleet")
	currentRepositoryPath := createTestRepository(t, filepath.Join(targetRootPath, "gix"))
	siblingRepositoryPath := createTestRepository(t, filepath.Join(targetRootPath, "alpha"))
	nestedWorkingDirectory := filepath.Join(currentRepositoryPath, "internal")
	require.NoError(t, os.MkdirAll(nestedWorkingDirectory, 0o755))

	capturedCatalog := web.RepositoryCatalog{}
	withWorkingDirectory(t, nestedWorkingDirectory, func() {
		application := NewApplication()
		configureApplicationWithTestConfig(t, application)
		application.webRunner = func(executionContext context.Context, options web.ServerOptions) error {
			capturedCatalog = options.LoadRepositories(executionContext)
			return nil
		}

		executionError := application.ExecuteWithOptions(ExecutionOptions{
			Arguments:     []string{"web", "--roots", "../.."},
			Context:       context.Background(),
			ExitOnVersion: false,
		})

		require.NoError(t, executionError)
	})

	require.Equal(t, webLaunchModeConfiguredRootsConstant, capturedCatalog.LaunchMode)
	require.Equal(t, canonicalPath(t, targetRootPath), canonicalPath(t, capturedCatalog.LaunchPath))
	require.Len(t, capturedCatalog.LaunchRoots, 1)
	require.Equal(t, canonicalPath(t, targetRootPath), canonicalPath(t, capturedCatalog.LaunchRoots[0]))
	require.Len(t, capturedCatalog.Repositories, 2)
	require.Equal(t, canonicalPath(t, siblingRepositoryPath), canonicalPath(t, capturedCatalog.Repositories[0].Path))
	require.Equal(t, canonicalPath(t, currentRepositoryPath), canonicalPath(t, capturedCatalog.Repositories[1].Path))
	require.False(t, capturedCatalog.Repositories[0].ContextCurrent)
	require.False(t, capturedCatalog.Repositories[1].ContextCurrent)
	require.Empty(t, capturedCatalog.SelectedRepositoryID)
}

func TestExecuteWithOptionsRejectsInvalidWebFlagsBeforeConfiguration(t *testing.T) {
	for _, testCase := range []struct {
		flag string
		want string
	}{
		{flag: "--bind=", want: webBindRequiredConstant},
		{flag: "--port=invalid", want: `invalid web port "invalid"`},
		{flag: "--port=65536", want: "web port must be between 1 and 65535, got 65536"},
	} {
		t.Run(testCase.flag, func(t *testing.T) {
			application := NewApplication()
			executionError := application.ExecuteWithOptions(ExecutionOptions{
				Arguments: []string{"web", testCase.flag, "--config", filepath.Join(t.TempDir(), "missing.yml")},
			})
			require.EqualError(t, executionError, testCase.want)
		})
	}
}

func TestRepositoryCatalogUsesCurrentRepositoryContext(t *testing.T) {
	rootPath := t.TempDir()
	repositoryPath := createTestRepository(t, filepath.Join(rootPath, "workspace", "example"))
	nestedRepositoryPath := createTestRepository(t, filepath.Join(repositoryPath, "plugins", "other"))
	createTestBranch(t, repositoryPath, "feature/demo")

	nestedWorkingDirectory := filepath.Join(repositoryPath, "internal")
	require.NoError(t, os.MkdirAll(nestedWorkingDirectory, 0o755))
	withWorkingDirectory(t, nestedWorkingDirectory, func() {
		application := NewApplication()
		catalog := application.repositoryCatalog(context.Background(), nil)

		require.Equal(t, "current_repo", catalog.LaunchMode)
		require.Equal(t, canonicalPath(t, nestedWorkingDirectory), canonicalPath(t, catalog.LaunchPath))
		require.Equal(t, canonicalPath(t, repositoryPath), canonicalPath(t, catalog.ExplorerRoot))
		require.Len(t, catalog.Repositories, 2)
		require.Equal(t, canonicalPath(t, repositoryPath), canonicalPath(t, catalog.Repositories[0].Path))
		require.Equal(t, canonicalPath(t, nestedRepositoryPath), canonicalPath(t, catalog.Repositories[1].Path))
		require.Equal(t, "feature/demo", catalog.Repositories[0].CurrentBranch)
		require.True(t, catalog.Repositories[0].ContextCurrent)
		require.False(t, catalog.Repositories[1].ContextCurrent)
		require.Equal(t, catalog.Repositories[0].ID, catalog.SelectedRepositoryID)
	})
}

func TestRepositoryCatalogIncludesCurrentRepositoryWithExternalGitDirectory(t *testing.T) {
	repositoryPath := createTestRepository(t, filepath.Join(t.TempDir(), "repository"))
	metadataPath := filepath.Join(t.TempDir(), "metadata")
	require.NoError(t, os.Rename(filepath.Join(repositoryPath, ".git"), metadataPath))
	t.Setenv("GIT_DIR", metadataPath)
	t.Setenv("GIT_WORK_TREE", repositoryPath)

	withWorkingDirectory(t, repositoryPath, func() {
		catalog := NewApplication().repositoryCatalog(context.Background(), nil)
		require.Empty(t, catalog.Error)
		require.True(t, catalog.ExternalGitMetadata)
		require.Len(t, catalog.Repositories, 1)
		repository := catalog.Repositories[0]
		require.Equal(t, canonicalPath(t, repositoryPath), canonicalPath(t, repository.Path))
		require.True(t, repository.ContextCurrent)
		require.Equal(t, repository.ID, catalog.SelectedRepositoryID)
	})
}

func TestRepositoryCatalogDiscoversRepositoriesBeneathWorkingDirectory(t *testing.T) {
	rootPath := t.TempDir()
	firstRepository := createTestRepository(t, filepath.Join(rootPath, "alpha"))
	secondRepository := createTestRepository(t, filepath.Join(rootPath, "nested", "beta"))
	createTestBranch(t, secondRepository, "feature/demo")

	withWorkingDirectory(t, rootPath, func() {
		application := NewApplication()
		catalog := application.repositoryCatalog(context.Background(), nil)

		require.Equal(t, "discovered_repositories", catalog.LaunchMode)
		require.Equal(t, canonicalPath(t, rootPath), canonicalPath(t, catalog.LaunchPath))
		require.Equal(t, canonicalPath(t, rootPath), canonicalPath(t, catalog.ExplorerRoot))
		require.Len(t, catalog.Repositories, 2)
		require.Equal(t, canonicalPath(t, firstRepository), canonicalPath(t, catalog.Repositories[0].Path))
		require.Equal(t, canonicalPath(t, secondRepository), canonicalPath(t, catalog.Repositories[1].Path))
		require.False(t, catalog.Repositories[0].ContextCurrent)
		require.False(t, catalog.Repositories[1].ContextCurrent)
		require.Empty(t, catalog.SelectedRepositoryID)
	})
}

func TestRepositoryCatalogUsesExplicitLaunchRoots(t *testing.T) {
	rootPath := t.TempDir()
	firstRootPath := filepath.Join(rootPath, "fleet", "alpha")
	secondRootPath := filepath.Join(rootPath, "fleet", "beta")
	firstRepositoryPath := createTestRepository(t, filepath.Join(firstRootPath, "example"))
	secondRepositoryPath := createTestRepository(t, filepath.Join(secondRootPath, "other"))
	createTestRepository(t, filepath.Join(rootPath, "ignored", "skip"))
	nestedWorkingDirectory := filepath.Join(secondRepositoryPath, "internal")
	require.NoError(t, os.MkdirAll(nestedWorkingDirectory, 0o755))

	withWorkingDirectory(t, nestedWorkingDirectory, func() {
		application := NewApplication()
		catalog := application.repositoryCatalog(context.Background(), []string{firstRootPath, secondRootPath})

		require.Equal(t, webLaunchModeConfiguredRootsConstant, catalog.LaunchMode)
		require.Equal(t, canonicalPath(t, filepath.Join(rootPath, "fleet")), canonicalPath(t, catalog.LaunchPath))
		require.Len(t, catalog.LaunchRoots, 2)
		require.Equal(t, []string{canonicalPath(t, firstRootPath), canonicalPath(t, secondRootPath)}, []string{
			canonicalPath(t, catalog.LaunchRoots[0]),
			canonicalPath(t, catalog.LaunchRoots[1]),
		})
		require.Equal(t, canonicalPath(t, filepath.Join(rootPath, "fleet")), canonicalPath(t, catalog.ExplorerRoot))
		require.Len(t, catalog.Repositories, 2)
		require.Equal(t, canonicalPath(t, firstRepositoryPath), canonicalPath(t, catalog.Repositories[0].Path))
		require.Equal(t, canonicalPath(t, secondRepositoryPath), canonicalPath(t, catalog.Repositories[1].Path))
		require.False(t, catalog.Repositories[0].ContextCurrent)
		require.False(t, catalog.Repositories[1].ContextCurrent)
		require.Empty(t, catalog.SelectedRepositoryID)
	})
}

func TestWebDirectoryBrowserShowsOnlyRepositoryBranches(t *testing.T) {
	rootPath := t.TempDir()
	containerPath := filepath.Join(rootPath, "Folder C")
	require.NoError(t, os.MkdirAll(filepath.Join(containerPath, "Folder A"), 0o755))
	repositoryPath := createTestRepository(t, filepath.Join(containerPath, "Folder B"))
	createTestBranch(t, repositoryPath, "feature/demo")

	application := NewApplication()
	directoryBrowser := application.newWebDirectoryBrowser()

	type expectedFolder struct {
		name           string
		path           string
		repositoryPath string
		currentBranch  string
	}

	testCases := []struct {
		name            string
		browsePath      string
		expectedFolders []expectedFolder
	}{
		{
			name:       "ancestor folder remains visible when it contains a repository descendant",
			browsePath: rootPath,
			expectedFolders: []expectedFolder{
				{
					name: "Folder C",
					path: containerPath,
				},
			},
		},
		{
			name:       "non repository siblings stay hidden beneath visible ancestor folder",
			browsePath: containerPath,
			expectedFolders: []expectedFolder{
				{
					name:           "Folder B",
					path:           repositoryPath,
					repositoryPath: repositoryPath,
					currentBranch:  "feature/demo",
				},
			},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			listing := directoryBrowser(context.Background(), testCase.browsePath)

			require.Empty(t, listing.Error)
			require.Equal(t, canonicalPath(t, testCase.browsePath), canonicalPath(t, listing.Path))
			require.Len(t, listing.Folders, len(testCase.expectedFolders))

			for folderIndex, expectedFolder := range testCase.expectedFolders {
				actualFolder := listing.Folders[folderIndex]
				require.Equal(t, expectedFolder.name, actualFolder.Name)
				require.Equal(t, canonicalPath(t, expectedFolder.path), canonicalPath(t, actualFolder.Path))

				if len(expectedFolder.repositoryPath) == 0 {
					require.Nil(t, actualFolder.Repository)
					continue
				}

				require.NotNil(t, actualFolder.Repository)
				require.Equal(t, dynamicWebRepositoryID(expectedFolder.repositoryPath), actualFolder.Repository.ID)
				require.Equal(t, expectedFolder.name, actualFolder.Repository.Name)
				require.Equal(t, canonicalPath(t, expectedFolder.repositoryPath), canonicalPath(t, actualFolder.Repository.Path))
				require.Equal(t, expectedFolder.currentBranch, actualFolder.Repository.CurrentBranch)
				require.False(t, actualFolder.Repository.ContextCurrent)
			}
		})
	}
}

func TestWebServerServesRepositoryWorkspaceAndRemovesLegacyEndpoints(t *testing.T) {
	scope := web.RepositoryScope{LaunchPath: "/tmp/example", ExplorerRoot: "/tmp/example", LaunchMode: "current_repo"}
	server, serverError := web.NewServer(web.ServerOptions{
		Address: "127.0.0.1:8080",
		LoadRepositoryScope: func(context.Context) (web.RepositoryScope, error) {
			return scope, nil
		},
		LoadRepositories: func(context.Context) web.RepositoryCatalog {
			return web.RepositoryCatalog{
				RepositoryScope:      scope,
				SelectedRepositoryID: "repo-001",
				Repositories: []web.RepositoryDescriptor{
					{
						ID:             "repo-001",
						Name:           "example",
						Path:           "/tmp/example",
						CurrentBranch:  "feature/demo",
						DefaultBranch:  "master",
						Dirty:          false,
						ContextCurrent: true,
					},
				},
			}
		},
		BrowseDirectories: func(_ context.Context, folderPath string) web.DirectoryListing {
			return web.DirectoryListing{
				Path: folderPath,
				Folders: []web.FolderDescriptor{
					{
						Name: "example",
						Path: "/tmp/example",
						Repository: &web.RepositoryDescriptor{
							ID:             "repo-001",
							Name:           "example",
							Path:           "/tmp/example",
							CurrentBranch:  "feature/demo",
							DefaultBranch:  "master",
							Dirty:          false,
							ContextCurrent: true,
						},
					},
				},
			}
		},
		InspectAudit: func(_ context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
			return web.AuditInspectionResponse{
				Roots: request.Roots,
				Rows: []web.AuditInspectionRow{
					{
						Path:                   "/tmp/custom/example",
						FolderName:             "example",
						IsGitRepository:        true,
						FinalGitHubRepository:  "canonical/example",
						OriginRemoteStatus:     "configured",
						NameMatches:            "yes",
						RemoteDefaultBranch:    "main",
						LocalBranch:            "main",
						InSync:                 "yes",
						RemoteProtocol:         "https",
						OriginMatchesCanonical: "yes",
						WorktreeDirty:          "no",
						DirtyFiles:             "",
						AvailableActions:       []web.AuditChangeKind{web.AuditChangeKindConvertProtocol},
					},
				},
			}
		},
		ApplyAuditChanges: func(_ context.Context, request web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
			return web.AuditChangeApplyResponse{
				Results: []web.AuditChangeApplyResult{
					{
						ID:      request.Changes[0].ID,
						Kind:    request.Changes[0].Kind,
						Path:    request.Changes[0].Path,
						Status:  "succeeded",
						Message: "queued change applied",
					},
				},
			}
		},
	})
	require.NoError(t, serverError)

	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()

	indexResponse, indexError := http.Get(httpServer.URL)
	require.NoError(t, indexError)
	defer indexResponse.Body.Close()
	require.Equal(t, http.StatusOK, indexResponse.StatusCode)

	var indexDocument bytes.Buffer
	_, copyError := indexDocument.ReadFrom(indexResponse.Body)
	require.NoError(t, copyError)
	require.Contains(t, indexDocument.String(), "<title>gix · Repositories</title>")
	require.Contains(t, indexDocument.String(), `id="checkout-panel"`)
	require.Contains(t, indexDocument.String(), `id="operation-panel"`)
	require.Contains(t, indexDocument.String(), `id="audit-workspace"`)
	require.Contains(t, indexDocument.String(), `id="audit-inspection-status"`)
	require.Contains(t, indexDocument.String(), "Queued Actions")
	require.Contains(t, indexDocument.String(), "Apply Results")
	require.NotContains(t, indexDocument.String(), "Workflow Actions")
	require.NotContains(t, indexDocument.String(), "Queue workflow action")
	require.NotContains(t, indexDocument.String(), "id=\"command-groups\"")
	require.NotContains(t, indexDocument.String(), "id=\"workflow-primitive-select\"")
	require.NotContains(t, indexDocument.String(), "id=\"run-command\"")

	readEmbeddedAsset := func(assetPath string) string {
		assetResponse, assetError := http.Get(httpServer.URL + assetPath)
		require.NoError(t, assetError)
		defer assetResponse.Body.Close()
		require.Equal(t, http.StatusOK, assetResponse.StatusCode)

		var assetContents bytes.Buffer
		_, assetCopyError := assetContents.ReadFrom(assetResponse.Body)
		require.NoError(t, assetCopyError)
		return assetContents.String()
	}

	applicationScript := readEmbeddedAsset("/assets/app.js")
	require.Contains(t, applicationScript, "from \"./main.js\"")

	mainScript := readEmbeddedAsset("/assets/main.js")
	require.Contains(t, mainScript, "from \"./repo_tree.js\"")
	require.Contains(t, mainScript, "from \"./audit.js\"")

	auditScript := readEmbeddedAsset("/assets/audit.js")
	require.Contains(t, auditScript, "from \"./shared.js\"")
	require.Contains(t, auditScript, "from \"./repo_tree.js\"")

	repositoryTreeScript := readEmbeddedAsset("/assets/repo_tree.js")
	require.Contains(t, repositoryTreeScript, "from \"./third_party/wunderbaum/wunderbaum.esm.min.js\"")
	require.Contains(t, repositoryTreeScript, "from \"./shared.js\"")

	sharedScript := readEmbeddedAsset("/assets/shared.js")
	require.Contains(t, sharedScript, "export const state = {")

	repositoriesResponse, repositoriesError := http.Get(httpServer.URL + "/api/repos")
	require.NoError(t, repositoriesError)
	defer repositoriesResponse.Body.Close()
	require.Equal(t, http.StatusOK, repositoriesResponse.StatusCode)

	var repositories web.RepositoryCatalog
	require.NoError(t, json.NewDecoder(repositoriesResponse.Body).Decode(&repositories))
	require.Equal(t, "/tmp/example", repositories.LaunchPath)
	require.Equal(t, "/tmp/example", repositories.ExplorerRoot)
	require.Len(t, repositories.Repositories, 1)
	require.Equal(t, "repo-001", repositories.Repositories[0].ID)
	require.Equal(t, "feature/demo", repositories.Repositories[0].CurrentBranch)

	foldersResponse, foldersError := http.Get(httpServer.URL + "/api/folders?path=" + url.QueryEscape("/tmp"))
	require.NoError(t, foldersError)
	defer foldersResponse.Body.Close()
	require.Equal(t, http.StatusOK, foldersResponse.StatusCode)

	var folders web.DirectoryListing
	require.NoError(t, json.NewDecoder(foldersResponse.Body).Decode(&folders))
	require.Equal(t, "/tmp", folders.Path)
	require.Len(t, folders.Folders, 1)
	require.Equal(t, "/tmp/example", folders.Folders[0].Path)

	auditBody := strings.NewReader(`{"roots":["/tmp/custom"],"include_all":true}`)
	auditResponse, auditError := http.Post(httpServer.URL+"/api/audit/inspections", "application/json", auditBody)
	require.NoError(t, auditError)
	defer auditResponse.Body.Close()
	require.Equal(t, http.StatusOK, auditResponse.StatusCode)

	var auditInspection web.AuditInspectionResponse
	require.NoError(t, json.NewDecoder(auditResponse.Body).Decode(&auditInspection))
	require.Equal(t, []string{"/tmp/custom"}, auditInspection.Roots)
	require.Len(t, auditInspection.Rows, 1)
	require.Equal(t, "/tmp/custom/example", auditInspection.Rows[0].Path)
	require.Equal(t, []web.AuditChangeKind{web.AuditChangeKindConvertProtocol}, auditInspection.Rows[0].AvailableActions)

	applyBody, encodeError := json.Marshal(web.AuditChangeApplyRequest{Changes: []web.AuditQueuedChange{{
		ID: "chg-001", Kind: web.AuditChangeKindRenameFolder, Path: t.TempDir(), RequireClean: true,
	}}})
	require.NoError(t, encodeError)
	applyRequest, createRequestError := http.NewRequest(http.MethodPost, httpServer.URL+"/api/operations", bytes.NewReader(applyBody))
	require.NoError(t, createRequestError)
	applyRequest.Header.Set("Content-Type", "application/json")
	applyRequest.Header.Set("Idempotency-Key", "audit-test-change")
	applyResponse, applyError := http.DefaultClient.Do(applyRequest)
	require.NoError(t, applyError)
	defer applyResponse.Body.Close()
	require.Equal(t, http.StatusCreated, applyResponse.StatusCode)

	var applyInspection web.AuditChangeApplyResponse
	require.NoError(t, json.NewDecoder(applyResponse.Body).Decode(&applyInspection))
	require.Len(t, applyInspection.Results, 1)
	require.Equal(t, "chg-001", applyInspection.Results[0].ID)
	require.Equal(t, "succeeded", applyInspection.Results[0].Status)

	legacyEndpoints := []string{
		"/api/audit/operations",
		"/api/commands",
		"/api/branches",
		"/api/repos/repo-001/branches",
		"/api/workflow/primitives",
		"/api/runs",
	}
	for _, endpoint := range legacyEndpoints {
		response, requestError := http.Get(httpServer.URL + endpoint)
		require.NoError(t, requestError)
		response.Body.Close()
		require.Equal(t, http.StatusNotFound, response.StatusCode, endpoint)
	}
}

func TestWebAuditChangeExecutorCommitChangesCommitsDirtyWorktree(t *testing.T) {
	repositoryPath := createTestRepository(t, filepath.Join(t.TempDir(), "workspace", "example"))
	runGitCommand(t, repositoryPath, "config", "user.name", "gix-test")
	runGitCommand(t, repositoryPath, "config", "user.email", "test@example.com")
	require.NoError(t, os.WriteFile(filepath.Join(repositoryPath, "README.md"), []byte("updated\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repositoryPath, "notes.txt"), []byte("draft\n"), 0o644))

	stubClient := &stubWebChatClient{response: "feat: commit pending changes"}

	application := NewApplication()
	application.configuration.LLM = applicationTestLLMConfiguration()
	application.configuration.LLM.OpenAI.Credential = "test-token"
	application.configuration.LLM.LLMProxy.Credential = ""
	application.llmClientFactory = func(configuration llmclient.Config) (llm.ChatClient, error) {
		require.Equal(t, llmclient.TransportOpenAICompatible, configuration.Transport)
		require.Equal(t, llmclient.FallbackProvider, configuration.Provider)
		require.Equal(t, "https://api.openai.com/v1", configuration.BaseURL)
		require.Equal(t, "gpt-5.6-terra", configuration.Model)
		require.Equal(t, "test-token", configuration.APIKey)
		return stubClient, nil
	}

	response := applyOneWebAuditTestChange(t, application, http.StatusCreated, web.AuditQueuedChange{
		ID: "chg-001", Kind: web.AuditChangeKindCommitChanges, Path: repositoryPath,
	})

	require.Empty(t, response.Error)
	require.Len(t, response.Results, 1)
	require.Equal(t, "succeeded", response.Results[0].Status)
	require.Equal(t, "Changes committed", response.Results[0].Message)
	require.Contains(t, response.Results[0].Stdout, "Generated commit message:")
	require.Contains(t, stubClient.lastRequest.Messages[1].Content, "Diff source: STAGED")

	commitMessage := strings.TrimSpace(runGitCommandOutput(t, repositoryPath, "log", "-1", "--pretty=%B"))
	require.Equal(t, "feat: commit pending changes", commitMessage)
	require.Empty(t, strings.TrimSpace(runGitCommandOutput(t, repositoryPath, "status", "--short")))
}

type unresponsiveWebChatClient struct{}

func (unresponsiveWebChatClient) Chat(context.Context, llm.ChatRequest) (string, error) {
	return "", context.DeadlineExceeded
}

func TestWebAuditCommitReportsUnresponsiveLLMConnection(t *testing.T) {
	repositoryPath := createTestRepository(t, filepath.Join(t.TempDir(), "workspace", "example"))
	runGitCommand(t, repositoryPath, "config", "user.name", "gix-test")
	runGitCommand(t, repositoryPath, "config", "user.email", "test@example.com")
	require.NoError(t, os.WriteFile(filepath.Join(repositoryPath, "notes.txt"), []byte("draft\n"), 0o644))
	application := NewApplication()
	application.configuration.LLM = applicationTestLLMConfiguration()
	application.configuration.LLM.OpenAI.Credential = "test-token"
	application.configuration.LLM.LLMProxy.Credential = "test-proxy-token"
	application.configuration.LLM.OpenAI.Priority = 2
	application.configuration.LLM.LLMProxy.Priority = 1
	application.llmClientFactory = func(configuration llmclient.Config) (llm.ChatClient, error) {
		if configuration.Transport == llmclient.TransportLLMProxy {
			return unresponsiveWebChatClient{}, nil
		}
		return &stubWebChatClient{response: "feat: commit pending changes"}, nil
	}

	response := applyOneWebAuditTestChange(t, application, http.StatusCreated, web.AuditQueuedChange{
		ID: "chg-001", Kind: web.AuditChangeKindCommitChanges, Path: repositoryPath,
	})

	require.Len(t, response.Results, 1)
	require.Equal(t, "succeeded", response.Results[0].Status, response.Results[0].Error)
	require.Equal(t, "LLM connection llm_proxy did not respond. Gix now tries openai first.\n", response.Results[0].Stderr)
	require.NotContains(t, response.Results[0].Stdout, "did not respond")
}

func TestWebAuditChangeExecutorUpdateChangelogInsertsNextVersionSection(t *testing.T) {
	repositoryPath := createTestRepository(t, filepath.Join(t.TempDir(), "workspace", "example"))
	configureWebAuditChangelogOrigin(t, repositoryPath)
	runGitCommand(t, repositoryPath, "update-ref", "--no-deref", "-d", "refs/remotes/origin/HEAD")
	runGitCommand(t, repositoryPath, "tag", "v1.2.3")
	require.NoError(t, os.WriteFile(filepath.Join(repositoryPath, "committed.txt"), []byte("released change\n"), 0o644))
	runGitCommand(t, repositoryPath, "add", "committed.txt")
	runGitCommand(t, repositoryPath, "commit", "-m", "feat: add released change")
	require.NoError(t, os.WriteFile(filepath.Join(repositoryPath, "feature.txt"), []byte("pending feature\n"), 0o644))
	require.NoError(t, os.WriteFile(
		filepath.Join(repositoryPath, "CHANGELOG.md"),
		[]byte("# Changelog\n\n## [v1.2.3]\n\n### Features ✨\n- _No changes._\n"),
		0o644,
	))

	releaseDate := time.Now().Format("2006-01-02")
	stubClient := &stubWebChatClient{
		response: "## [v1.2.4] - " + releaseDate + "\n\n### Features ✨\n- Add pending feature.\n\n### Improvements ⚙️\n- _No changes._\n\n### Bug Fixes 🐛\n- _No changes._\n\n### Testing 🧪\n- _No changes._\n\n### Docs 📚\n- _No changes._",
	}

	application := NewApplication()
	application.configuration.LLM = applicationTestLLMConfiguration()
	application.configuration.LLM.OpenAI.Credential = "test-token"
	application.configuration.LLM.LLMProxy.Credential = ""
	application.llmClientFactory = func(configuration llmclient.Config) (llm.ChatClient, error) {
		require.Equal(t, llmclient.TransportOpenAICompatible, configuration.Transport)
		require.Equal(t, llmclient.FallbackProvider, configuration.Provider)
		require.Equal(t, "https://api.openai.com/v1", configuration.BaseURL)
		require.Equal(t, "gpt-5.6-terra", configuration.Model)
		require.Equal(t, "test-token", configuration.APIKey)
		return stubClient, nil
	}

	response := applyOneWebAuditTestChange(t, application, http.StatusCreated, web.AuditQueuedChange{
		ID: "chg-002", Kind: web.AuditChangeKindUpdateChangelog, Path: repositoryPath,
	})

	require.Empty(t, response.Error)
	require.Len(t, response.Results, 1)
	require.Equal(t, "succeeded", response.Results[0].Status)
	require.Equal(t, "Changelog updated", response.Results[0].Message)
	require.Contains(t, stubClient.lastRequest.Messages[1].Content, "Pending worktree status:")
	require.Contains(t, stubClient.lastRequest.Messages[1].Content, "feature.txt")

	changelogContents, readError := os.ReadFile(filepath.Join(repositoryPath, "CHANGELOG.md"))
	require.NoError(t, readError)
	require.Contains(t, string(changelogContents), "## [v1.2.4] - "+releaseDate)
	require.Contains(t, string(changelogContents), "## [v1.2.3]")
}

func TestWebAuditChangeExecutorUpdateChangelogRejectsTaggedHead(t *testing.T) {
	repositoryPath := createTestRepository(t, filepath.Join(t.TempDir(), "workspace", "example"))
	configureWebAuditChangelogOrigin(t, repositoryPath)
	runGitCommand(t, repositoryPath, "tag", "v1.2.3")
	require.NoError(t, os.WriteFile(filepath.Join(repositoryPath, "feature.txt"), []byte("pending feature\n"), 0o644))

	t.Setenv("OPENAI_API_KEY", "test-token")
	application := NewApplication()
	application.llmClientFactory = func(configuration llmclient.Config) (llm.ChatClient, error) {
		return &stubWebChatClient{response: "## [v1.2.4]\n"}, nil
	}

	response := applyOneWebAuditTestChange(t, application, http.StatusConflict, web.AuditQueuedChange{
		ID: "chg-003", Kind: web.AuditChangeKindUpdateChangelog, Path: repositoryPath,
	})

	require.Len(t, response.Results, 1)
	require.Equal(t, "failed", response.Results[0].Status)
	require.Contains(t, response.Results[0].Error, webAuditChangeChangelogTaggedRejected)
}

func TestWebAuditChangeExecutorUpdateChangelogRejectsNonDefaultBranch(t *testing.T) {
	repositoryPath := createTestRepository(t, filepath.Join(t.TempDir(), "workspace", "example"))
	configureWebAuditChangelogOrigin(t, repositoryPath)
	runGitCommand(t, repositoryPath, "tag", "v1.2.3")
	require.NoError(t, os.WriteFile(filepath.Join(repositoryPath, "committed.txt"), []byte("released change\n"), 0o644))
	runGitCommand(t, repositoryPath, "add", "committed.txt")
	runGitCommand(t, repositoryPath, "commit", "-m", "feat: add released change")
	runGitCommand(t, repositoryPath, "checkout", "-b", "feature/demo")
	runGitCommand(t, repositoryPath, "update-ref", "refs/remotes/origin/feature/demo", "HEAD")
	runGitCommand(t, repositoryPath, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/feature/demo")
	require.NoError(t, os.WriteFile(filepath.Join(repositoryPath, "feature.txt"), []byte("pending feature\n"), 0o644))

	t.Setenv("OPENAI_API_KEY", "test-token")
	application := NewApplication()
	application.llmClientFactory = func(configuration llmclient.Config) (llm.ChatClient, error) {
		return &stubWebChatClient{response: "## [v1.2.4]\n"}, nil
	}

	response := applyOneWebAuditTestChange(t, application, http.StatusConflict, web.AuditQueuedChange{
		ID: "chg-004", Kind: web.AuditChangeKindUpdateChangelog, Path: repositoryPath,
	})

	require.Len(t, response.Results, 1)
	require.Equal(t, "failed", response.Results[0].Status)
	require.Contains(t, response.Results[0].Error, webAuditChangeChangelogBranchRejected)
}

func TestWebAuditChangelogAcceptsRemoteDefaultWithStaleLocalOriginHead(t *testing.T) {
	repositoryPath := createTestRepository(t, filepath.Join(t.TempDir(), "example"))
	configureWebAuditChangelogOrigin(t, repositoryPath)
	runGitCommand(t, repositoryPath, "update-ref", "refs/remotes/origin/previous-default", "HEAD")
	runGitCommand(t, repositoryPath, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/previous-default")

	executor, _, err := NewApplication().webGitDependencies()
	require.NoError(t, err)
	require.NoError(t, validateWebAuditChangelogEligibility(context.Background(), executor, repositoryPath))
}

func configureWebAuditChangelogOrigin(t *testing.T, repositoryPath string) {
	t.Helper()
	remotePath := filepath.Join(t.TempDir(), "origin.git")
	runGitCommand(t, "", "init", "--bare", "--initial-branch=master", remotePath)
	runGitCommand(t, repositoryPath, "remote", "add", "origin", remotePath)
	runGitCommand(t, repositoryPath, "push", "origin", "master")
}

func TestUpsertWebChangelogSectionReplacesExistingHeading(t *testing.T) {
	updatedContents, updateError := upsertWebChangelogSection(
		"# Changelog\n\n## [v1.2.4]\n\n### Features ✨\n- Old feature.\n\n## [v1.2.3]\n\n### Features ✨\n- Prior release.\n",
		"## [v1.2.4]\n\n### Features ✨\n- New feature.\n",
	)
	require.NoError(t, updateError)
	require.Equal(t, 1, strings.Count(updatedContents, "## [v1.2.4]"))
	require.Contains(t, updatedContents, "- New feature.")
	require.Contains(t, updatedContents, "## [v1.2.3]")
}

func TestWebAuditChangeResultStatusMarksSkippedOutcomes(t *testing.T) {
	outcome := workflow.ExecutionOutcome{
		ReporterSummaryData: shared.SummaryData{
			StepOutcomeCounts: map[string]map[string]int{
				"audit-sync": {
					"skipped": 1,
				},
			},
		},
	}

	require.Equal(t, webAuditChangeStatusSkippedConstant, webAuditChangeResultStatus(outcome, nil))
	require.Equal(t, webAuditChangeStatusSucceededConstant, webAuditChangeResultStatus(workflow.ExecutionOutcome{}, nil))
	require.Equal(t, webAuditChangeStatusFailedConstant, webAuditChangeResultStatus(workflow.ExecutionOutcome{}, errors.New("boom")))
}

func withWorkingDirectory(testingInstance *testing.T, workingDirectory string, callback func()) {
	testingInstance.Helper()

	previousWorkingDirectory, workingDirectoryError := os.Getwd()
	require.NoError(testingInstance, workingDirectoryError)
	require.NoError(testingInstance, os.Chdir(workingDirectory))
	defer func() {
		require.NoError(testingInstance, os.Chdir(previousWorkingDirectory))
	}()

	callback()
}

func createTestRepository(testingInstance *testing.T, repositoryPath string) string {
	testingInstance.Helper()

	require.NoError(testingInstance, os.MkdirAll(repositoryPath, 0o755))
	runGitCommand(testingInstance, "", "init", "-b", "master", repositoryPath)
	require.NoError(testingInstance, os.WriteFile(filepath.Join(repositoryPath, "README.md"), []byte("initial\n"), 0o644))
	runGitCommand(testingInstance, repositoryPath, "add", "README.md")
	runGitCommand(testingInstance, repositoryPath, "commit", "-m", "initial commit")
	return repositoryPath
}

func createTestBranch(testingInstance *testing.T, repositoryPath string, branchName string) {
	testingInstance.Helper()
	runGitCommand(testingInstance, repositoryPath, "checkout", "-b", branchName)
}

func runGitCommand(testingInstance *testing.T, workingDirectory string, arguments ...string) {
	testingInstance.Helper()

	command := exec.Command("git", arguments...)
	command.Dir = workingDirectory
	command.Env = append(
		os.Environ(),
		"GIT_AUTHOR_NAME=gix-test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=gix-test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)

	output, commandError := command.CombinedOutput()
	require.NoError(testingInstance, commandError, string(output))
}

func runGitCommandOutput(testingInstance *testing.T, workingDirectory string, arguments ...string) string {
	testingInstance.Helper()

	command := exec.Command("git", arguments...)
	command.Dir = workingDirectory
	command.Env = append(
		os.Environ(),
		"GIT_AUTHOR_NAME=gix-test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=gix-test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)

	output, commandError := command.CombinedOutput()
	require.NoError(testingInstance, commandError, string(output))
	return string(output)
}

type stubWebChatClient struct {
	lastRequest llm.ChatRequest
	response    string
	err         error
}

func (client *stubWebChatClient) Chat(ctx context.Context, request llm.ChatRequest) (string, error) {
	client.lastRequest = request
	if client.err != nil {
		return "", client.err
	}
	return client.response, nil
}

func canonicalPath(testingInstance *testing.T, path string) string {
	testingInstance.Helper()

	resolvedPath, resolveError := filepath.EvalSymlinks(path)
	require.NoError(testingInstance, resolveError)
	return resolvedPath
}
