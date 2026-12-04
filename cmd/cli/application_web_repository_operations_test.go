package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tyemirov/gix/internal/branches/syncflow"
	"github.com/tyemirov/gix/internal/llmclient"
	"github.com/tyemirov/gix/internal/repos/shared"
	"github.com/tyemirov/gix/internal/web"
	"github.com/tyemirov/utils/llm"
)

func TestWebAuditExactInspectionUsesOnlySelectedWorktrees(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := canonicalPath(t, t.TempDir())
	parent := createTestRepository(t, filepath.Join(root, " parent "))
	child := createTestRepository(t, filepath.Join(parent, "child"))
	subdirectory := filepath.Join(parent, "ordinary directory")
	require.NoError(t, os.Mkdir(subdirectory, 0o755))
	inspect := NewApplication().newWebAuditInspector()

	t.Run("exact parent excludes an unselected child", func(t *testing.T) {
		response := inspect(t.Context(), web.AuditInspectionRequest{Roots: []string{parent}, Exact: true})
		require.Empty(t, response.Error)
		require.Len(t, response.Rows, 1)
		require.Equal(t, parent, response.Rows[0].Path)
	})

	t.Run("exact selection includes an explicit child and deduplicates the parent", func(t *testing.T) {
		response := inspect(t.Context(), web.AuditInspectionRequest{
			Roots: []string{parent, parent + string(os.PathSeparator), child}, Exact: true,
		})
		require.Empty(t, response.Error)
		require.Len(t, response.Rows, 2)
		require.Equal(t, parent, response.Rows[0].Path)
		require.Equal(t, child, response.Rows[1].Path)
	})

	t.Run("exact selection deduplicates a checkout reached through a symbolic link", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("the Git test environment does not guarantee symlink support on Windows")
		}
		alias := filepath.Join(root, "alias")
		require.NoError(t, os.Symlink(parent, alias))
		response := inspect(t.Context(), web.AuditInspectionRequest{Roots: []string{alias, parent}, Exact: true})
		require.Empty(t, response.Error)
		require.Len(t, response.Rows, 1)
		require.Equal(t, alias, response.Rows[0].Path)
	})

	t.Run("folder inspection continues to discover nested checkouts", func(t *testing.T) {
		response := inspect(t.Context(), web.AuditInspectionRequest{Roots: []string{parent}})
		require.Empty(t, response.Error)
		require.Len(t, response.Rows, 2)
		require.Equal(t, parent, response.Rows[0].Path)
		require.Equal(t, child, response.Rows[1].Path)
	})

	bare := filepath.Join(root, "bare")
	runGitCommand(t, root, "init", "--bare", bare)
	for _, path := range []string{subdirectory, filepath.Join(root, "missing"), bare} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			response := inspect(t.Context(), web.AuditInspectionRequest{Roots: []string{parent, path}, Exact: true})
			require.Contains(t, response.Error, "Git worktree root")
			require.Contains(t, response.Error, filepath.Base(path))
			require.Empty(t, response.Rows)
		})
	}
}

func TestWebAuditProtocolChangesOnlyQueuedCheckout(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	parent := createTestRepository(t, filepath.Join(root, "parent"))
	child := createTestRepository(t, filepath.Join(parent, "child"))
	selected := filepath.Join(root, "selected-checkout")
	require.NoError(t, os.Symlink(parent, selected))
	const parentOrigin = "git@github.com:example/parent.git"
	const childOrigin = "git@github.com:example/child.git"
	runGitCommand(t, parent, "remote", "add", "origin", parentOrigin)
	runGitCommand(t, child, "remote", "add", "origin", childOrigin)

	operation := applyWebAuditTestBatch(t, root, NewApplication().newWebAuditChangeExecutor(), web.AuditQueuedChange{
		ID: "parent", Kind: web.AuditChangeKindConvertProtocol, Path: selected,
		SourceProtocol: "ssh", TargetProtocol: "https",
	})
	response := decodeWebAuditTestOperation(t, operation, http.StatusCreated)

	require.Len(t, response.Results, 1)
	require.Equal(t, "succeeded", response.Results[0].Status, response.Results[0].Error)
	require.Equal(t, selected, response.Results[0].Path)
	require.Equal(t, "https://github.com/example/parent.git\n", runGitCommandOutput(t, parent, "remote", "get-url", "origin"))
	require.Equal(t, childOrigin+"\n", runGitCommandOutput(t, child, "remote", "get-url", "origin"))
}

func TestWebAuditRejectsOutsideScopeForInspectionAndEntireBatch(t *testing.T) {
	root := t.TempDir()
	selected := filepath.Join(root, "selected")
	require.NoError(t, os.Mkdir(selected, 0o755))
	alias := filepath.Join(root, "outside")
	require.NoError(t, os.Symlink(t.TempDir(), alias))
	application := NewApplication()
	server, err := web.NewServer(web.ServerOptions{
		Address: "127.0.0.1:0",
		LoadRepositoryScope: func(ctx context.Context) (web.RepositoryScope, error) {
			return application.webRepositoryScope(ctx, []string{root})
		},
		LoadRepositories:  func(context.Context) web.RepositoryCatalog { return web.RepositoryCatalog{} },
		BrowseDirectories: func(context.Context, string) web.DirectoryListing { return web.DirectoryListing{} },
		InspectAudit: func(context.Context, web.AuditInspectionRequest) web.AuditInspectionResponse {
			t.Error("out-of-scope inspection reached its executor")
			return web.AuditInspectionResponse{}
		},
		ApplyAuditChanges: func(context.Context, web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
			t.Error("mixed-scope batch reached its executor")
			return web.AuditChangeApplyResponse{}
		},
		AuthorizeAuditPaths: application.authorizeWebAuditPaths([]string{root}),
	})
	require.NoError(t, err)
	post := func(path string, data any) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(data)
		require.NoError(t, err)
		request := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", "mixed-scope")
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		return response
	}

	inspection := post("/api/audit/inspections", web.AuditInspectionRequest{Roots: []string{alias}, Exact: true})
	require.Equal(t, http.StatusForbidden, inspection.Code, inspection.Body.String())
	batch := post("/api/operations", web.AuditChangeApplyRequest{Changes: []web.AuditQueuedChange{
		{ID: "selected", Kind: web.AuditChangeKindDeleteFolder, Path: selected, ConfirmDelete: true},
		{ID: "outside", Kind: web.AuditChangeKindUpdateCanonical, Path: alias},
	}})
	require.Equal(t, http.StatusForbidden, batch.Code, batch.Body.String())
	require.DirExists(t, selected)
}

func TestWebAuditAuthorizesTheDeletionEntry(t *testing.T) {
	root := t.TempDir()
	selected, referent := filepath.Join(root, "selected"), filepath.Join(root, "referent")
	for _, path := range []string{selected, referent} {
		require.NoError(t, os.Mkdir(path, 0o755))
	}
	outsideEntry := filepath.Join(t.TempDir(), "outside-entry")
	require.NoError(t, os.Symlink(referent, outsideEntry))
	var dispatched atomic.Bool
	server := httptest.NewServer(newWebAuditTestServer(t, root, func(context.Context, web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
		dispatched.Store(true)
		return web.AuditChangeApplyResponse{}
	}).Handler())
	defer server.Close()
	request := newWebAuditTestBatchRequest(t, server.URL+"/api/operations",
		web.AuditQueuedChange{ID: "selected", Kind: web.AuditChangeKindDeleteFolder, Path: selected, ConfirmDelete: true},
		web.AuditQueuedChange{ID: "outside", Kind: web.AuditChangeKindDeleteFolder, Path: outsideEntry, ConfirmDelete: true},
	)
	response, err := server.Client().Do(request)
	require.NoError(t, err)
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())

	require.Equal(t, http.StatusForbidden, response.StatusCode, string(body))
	require.False(t, dispatched.Load())
	link, err := os.Readlink(outsideEntry)
	require.NoError(t, err)
	require.Equal(t, referent, link)
	require.DirExists(t, selected)
	require.DirExists(t, referent)
}

func TestWebAuditRechecksCheckoutAliasBetweenChanges(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	first := createTestRepository(t, filepath.Join(root, "first"))
	second := createTestRepository(t, filepath.Join(root, "second"))
	alias := filepath.Join(root, "selected-checkout")
	outOfScope := t.TempDir()
	require.NoError(t, os.Symlink(second, alias))
	runGitCommand(t, first, "config", "user.name", "gix-test")
	runGitCommand(t, first, "config", "user.email", "test@example.com")
	require.NoError(t, os.WriteFile(filepath.Join(first, "README.md"), []byte("first approved change\n"), 0o644))

	application := NewApplication()
	application.configuration.LLM = applicationTestLLMConfiguration()
	application.configuration.LLM.OpenAI.Credential = "test-token"
	application.configuration.LLM.LLMProxy.Credential = ""
	application.llmClientFactory = func(llmclient.Config) (llm.ChatClient, error) {
		return mutatingWebChatClient{mutate: func() {
			require.NoError(t, os.Remove(alias))
			require.NoError(t, os.Symlink(outOfScope, alias))
		}}, nil
	}
	response := applyWebAuditTestBatch(t, root, application.newWebAuditChangeExecutor(),
		web.AuditQueuedChange{ID: "first", Kind: web.AuditChangeKindCommitChanges, Path: first},
		web.AuditQueuedChange{ID: "second", Kind: web.AuditChangeKindCommitChanges, Path: alias},
	)
	result := decodeWebAuditTestOperation(t, response, http.StatusConflict)
	require.Len(t, result.Results, 2)
	require.Equal(t, "succeeded", result.Results[0].Status, result.Results[0].Error)
	require.Equal(t, "failed", result.Results[1].Status)
	require.Equal(t, alias, result.Results[1].Path)
	require.Contains(t, result.Results[1].Error, "checkout target changed")
	require.Equal(t, "initial\n", runGitCommandOutput(t, second, "show", "HEAD:README.md"))
}

func TestWebAuditDeletionKeepsTheSelectedEntryIdentity(t *testing.T) {
	t.Run("deletion leaves the symlink referent intact", func(t *testing.T) {
		root, referent := t.TempDir(), t.TempDir()
		selected := filepath.Join(root, "selected-link")
		require.NoError(t, os.Symlink(referent, selected))
		response := applyWebAuditTestBatch(t, root, NewApplication().newWebAuditChangeExecutor(), web.AuditQueuedChange{
			ID: "link", Kind: web.AuditChangeKindDeleteFolder, Path: selected, ConfirmDelete: true,
		})
		result := decodeWebAuditTestOperation(t, response, http.StatusCreated)
		require.Len(t, result.Results, 1)
		require.Equal(t, selected, result.Results[0].Path)
		require.Equal(t, "succeeded", result.Results[0].Status)
		_, err := os.Lstat(selected)
		require.ErrorIs(t, err, os.ErrNotExist)
		require.DirExists(t, referent)
	})

	t.Run("the selected workspace root is an authorized entry", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "workspace")
		require.NoError(t, os.Mkdir(root, 0o755))
		response := applyWebAuditTestBatch(t, root, NewApplication().newWebAuditChangeExecutor(), web.AuditQueuedChange{
			ID: "workspace", Kind: web.AuditChangeKindDeleteFolder, Path: root, ConfirmDelete: true,
		})
		result := decodeWebAuditTestOperation(t, response, http.StatusCreated)
		require.Len(t, result.Results, 1)
		require.Equal(t, root, result.Results[0].Path)
		require.NoDirExists(t, root)
	})

	for _, target := range []string{"parent", "entry"} {
		t.Run("replacement of the bound "+target, func(t *testing.T) {
			root := t.TempDir()
			parent := filepath.Join(root, "parent")
			selected := filepath.Join(parent, "entry")
			require.NoError(t, os.MkdirAll(selected, 0o755))
			replacedPath := selected
			if target == "parent" {
				replacedPath = parent
			}
			moved := filepath.Join(root, "original")
			execute := NewApplication().newWebAuditChangeExecutor()
			response := applyWebAuditTestBatch(t, root, func(ctx context.Context, request web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
				require.NoError(t, os.Rename(replacedPath, moved))
				require.NoError(t, os.MkdirAll(selected, 0o755))
				return execute(ctx, request)
			}, web.AuditQueuedChange{ID: "entry", Kind: web.AuditChangeKindDeleteFolder, Path: selected, ConfirmDelete: true})
			result := decodeWebAuditTestOperation(t, response, http.StatusConflict)
			require.Len(t, result.Results, 1)
			require.Equal(t, selected, result.Results[0].Path)
			require.Contains(t, result.Results[0].Error, "folder deletion target changed")
			require.DirExists(t, selected)
			require.DirExists(t, moved)
		})
	}
}

func applyWebAuditTestBatch(t *testing.T, root string, apply web.AuditChangeExecutor, changes ...web.AuditQueuedChange) *httptest.ResponseRecorder {
	t.Helper()
	server := newWebAuditTestServer(t, root, apply)
	request := newWebAuditTestBatchRequest(t, "/api/operations", changes...)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	return response
}

func applyOneWebAuditTestChange(t *testing.T, application *Application, status int, change web.AuditQueuedChange) web.AuditChangeApplyResponse {
	t.Helper()
	response := applyWebAuditTestBatch(t, change.Path, application.newWebAuditChangeExecutor(), change)
	return decodeWebAuditTestOperation(t, response, status)
}

func newWebAuditTestServer(t *testing.T, root string, apply web.AuditChangeExecutor) *web.Server {
	t.Helper()
	application := NewApplication()
	server, err := web.NewServer(web.ServerOptions{
		Address: "127.0.0.1:0",
		LoadRepositoryScope: func(ctx context.Context) (web.RepositoryScope, error) {
			return application.webRepositoryScope(ctx, []string{root})
		},
		LoadRepositories:  func(context.Context) web.RepositoryCatalog { return web.RepositoryCatalog{} },
		BrowseDirectories: func(context.Context, string) web.DirectoryListing { return web.DirectoryListing{} },
		InspectAudit: func(context.Context, web.AuditInspectionRequest) web.AuditInspectionResponse {
			return web.AuditInspectionResponse{}
		},
		ApplyAuditChanges:   apply,
		AuthorizeAuditPaths: application.authorizeWebAuditPaths([]string{root}),
	})
	require.NoError(t, err)
	return server
}

func newWebAuditTestBatchRequest(t *testing.T, url string, changes ...web.AuditQueuedChange) *http.Request {
	t.Helper()
	body, err := json.Marshal(web.AuditChangeApplyRequest{Changes: changes})
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, bytes.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "deletion-scope")
	return request
}

func decodeWebAuditTestOperation(t *testing.T, response *httptest.ResponseRecorder, status int) web.AuditChangeApplyResponse {
	t.Helper()
	require.Equal(t, status, response.Code, response.Body.String())
	var result web.AuditChangeApplyResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &result))
	return result
}

type auditOriginReadHook struct {
	shared.GitRepositoryManager
	onRead func()
}

func (manager *auditOriginReadHook) GetRemoteURL(ctx context.Context, path, remote string) (string, error) {
	url, err := manager.GitRepositoryManager.GetRemoteURL(ctx, path, remote)
	if manager.onRead != nil {
		hook := manager.onRead
		manager.onRead = nil
		hook()
	}
	return url, err
}

func TestWebAuditOriginWriteRejectsLostNestedGitDirectory(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	parent := newOriginPlanCheckout(t, canonicalPath(t, t.TempDir()), "parent")
	child := newOriginPlanCheckout(t, parent, "child")
	dependencies, err := NewApplication().webTaskRunnerDependencies(io.Discard, io.Discard)
	require.NoError(t, err)
	dependencies.Workflow.RepositoryManager = &auditOriginReadHook{
		GitRepositoryManager: dependencies.Workflow.RepositoryManager,
		onRead: func() {
			require.NoError(t, os.Rename(filepath.Join(child, ".git"), filepath.Join(t.TempDir(), "metadata")))
		},
	}
	_, err = executeWebAuditWorkflowChange(t.Context(), dependencies.Workflow, child, web.AuditQueuedChange{
		Kind: web.AuditChangeKindConvertProtocol, SourceProtocol: "ssh", TargetProtocol: "https",
	}, syncflow.CommandConfiguration{})
	require.ErrorContains(t, err, "checkout identity changed")
	require.Equal(t, originPlanFixtureSSH+"parent.git\n", runGitCommandOutput(t, parent, "remote", "get-url", "origin"))
}
