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
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tyemirov/gix/internal/branches/syncflow"
	"github.com/tyemirov/gix/internal/repos/shared"
	"github.com/tyemirov/gix/internal/web"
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
	parent := createTestRepository(t, filepath.Join(t.TempDir(), "parent"))
	child := createTestRepository(t, filepath.Join(parent, "child"))
	const parentOrigin = "git@github.com:example/parent.git"
	const childOrigin = "git@github.com:example/child.git"
	runGitCommand(t, parent, "remote", "add", "origin", parentOrigin)
	runGitCommand(t, child, "remote", "add", "origin", childOrigin)

	response := NewApplication().newWebAuditChangeExecutor()(t.Context(), web.AuditChangeApplyRequest{
		Changes: []web.AuditQueuedChange{{
			ID: "parent", Kind: web.AuditChangeKindConvertProtocol, Path: parent,
			SourceProtocol: "ssh", TargetProtocol: "https",
		}},
	})

	require.Len(t, response.Results, 1)
	require.Equal(t, "succeeded", response.Results[0].Status, response.Results[0].Error)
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
	parent := newOriginPlanCheckout(t, t.TempDir(), "parent")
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
