package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tyemirov/gix/internal/llmclient"
	"github.com/tyemirov/gix/internal/web"
	"github.com/tyemirov/utils/llm"
)

type mutatingWebChatClient struct {
	mutate func()
}

func (client mutatingWebChatClient) Chat(context.Context, llm.ChatRequest) (string, error) {
	client.mutate()
	return "fix: commit inspected changes", nil
}

type changelogCheckoutReadHook struct {
	llm.ChatClient
	onRead func()
}

func (client changelogCheckoutReadHook) Chat(ctx context.Context, request llm.ChatRequest) (string, error) {
	value, err := client.ChatClient.Chat(ctx, request)
	client.onRead()
	return value, err
}

func TestWebAuditChangelogRejectsCheckoutRemovedDuringGeneration(t *testing.T) {
	repository := createTestRepository(t, filepath.Join(t.TempDir(), "repository"))
	configureWebAuditChangelogOrigin(t, repository)
	runGitCommand(t, repository, "tag", "v1.2.3")
	require.NoError(t, os.WriteFile(filepath.Join(repository, "committed.txt"), []byte("new change\n"), 0o644))
	runGitCommand(t, repository, "add", "committed.txt")
	runGitCommand(t, repository, "commit", "-m", "Add new change")
	require.NoError(t, os.WriteFile(filepath.Join(repository, "pending.txt"), []byte("pending\n"), 0o644))

	application := NewApplication()
	application.configuration.LLM = applicationTestLLMConfiguration()
	application.configuration.LLM.OpenAI.Credential = "test-token"
	application.configuration.LLM.LLMProxy.Credential = ""
	metadataPath := filepath.Join(t.TempDir(), "metadata")
	application.llmClientFactory = func(llmclient.Config) (llm.ChatClient, error) {
		return changelogCheckoutReadHook{
			ChatClient: &stubWebChatClient{response: "## [v1.2.4] - " + time.Now().Format("2006-01-02") + "\n\n### Features ✨\n- Add pending work."},
			onRead: func() {
				require.NoError(t, os.Rename(filepath.Join(repository, ".git"), metadataPath))
			},
		}, nil
	}
	response := application.newWebAuditChangeExecutor()(t.Context(), web.AuditChangeApplyRequest{
		Changes: []web.AuditQueuedChange{{ID: "changelog", Kind: web.AuditChangeKindUpdateChangelog, Path: repository}},
	})
	require.Len(t, response.Results, 1)
	require.Equal(t, "failed", response.Results[0].Status)
	require.Contains(t, response.Results[0].Error, "checkout identity changed")
	require.NoFileExists(t, filepath.Join(repository, "CHANGELOG.md"))
}

func TestWebAuditHonorsCanceledQueuedChanges(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	response := NewApplication().newWebAuditChangeExecutor()(ctx, web.AuditChangeApplyRequest{
		Changes: []web.AuditQueuedChange{{ID: "delete", Kind: web.AuditChangeKindDeleteFolder, Path: filepath.Join(t.TempDir(), "absent"), ConfirmDelete: true}},
	})
	require.Len(t, response.Results, 1)
	require.Equal(t, "skipped", response.Results[0].Status)
	require.Contains(t, response.Results[0].Error, "canceled")
}

func TestWebAuditCommitPreservesChangesDuringProviderCall(t *testing.T) {
	repository := createTestRepository(t, filepath.Join(t.TempDir(), "repository"))
	runGitCommand(t, repository, "config", "user.name", "gix-test")
	runGitCommand(t, repository, "config", "user.email", "test@example.com")
	file := filepath.Join(repository, "README.md")
	require.NoError(t, os.WriteFile(file, []byte("inspected change\n"), 0o644))
	application := NewApplication()
	application.configuration.LLM = applicationTestLLMConfiguration()
	application.configuration.LLM.OpenAI.Credential = "test-token"
	application.configuration.LLM.LLMProxy.Credential = ""
	application.llmClientFactory = func(llmclient.Config) (llm.ChatClient, error) {
		return mutatingWebChatClient{mutate: func() {
			require.NoError(t, os.WriteFile(file, []byte("outside writer\n"), 0o644))
		}}, nil
	}
	response := application.newWebAuditChangeExecutor()(context.Background(), web.AuditChangeApplyRequest{
		Changes: []web.AuditQueuedChange{{ID: "commit", Kind: web.AuditChangeKindCommitChanges, Path: repository}},
	})
	require.Len(t, response.Results, 1)
	require.Equal(t, "succeeded", response.Results[0].Status, response.Results[0].Error)
	require.Equal(t, "inspected change\n", runGitCommandOutput(t, repository, "show", "HEAD:README.md"))
	require.Empty(t, runGitCommandOutput(t, repository, "diff", "--cached", "--name-only"))
	require.Contains(t, runGitCommandOutput(t, repository, "diff", "--name-only"), "README.md")
	content, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, "outside writer\n", string(content))
}

func TestWebAuditCommitsFirstPendingChanges(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repository := t.TempDir()
	runGitCommand(t, repository, "init", "--initial-branch=first-release")
	runGitCommand(t, repository, "config", "user.name", "gix-test")
	runGitCommand(t, repository, "config", "user.email", "test@example.com")
	require.NoError(t, os.WriteFile(filepath.Join(repository, "notes.txt"), []byte("first tracked content\n"), 0o644))
	require.NoFileExists(t, filepath.Join(repository, ".git", "index"))

	application := NewApplication()
	application.configuration.LLM = applicationTestLLMConfiguration()
	application.configuration.LLM.OpenAI.Credential = "test-token"
	application.configuration.LLM.LLMProxy.Credential = ""
	client := &stubWebChatClient{response: "feat: add first project notes"}
	application.llmClientFactory = func(llmclient.Config) (llm.ChatClient, error) { return client, nil }
	ctx := t.Context()
	inspection := application.newWebAuditInspector()(ctx, web.AuditInspectionRequest{Roots: []string{repository}})
	require.Empty(t, inspection.Error)
	require.Len(t, inspection.Rows, 1)
	require.Equal(t, "first-release", inspection.Rows[0].LocalBranch)
	require.Contains(t, inspection.Rows[0].AvailableActions, web.AuditChangeKindCommitChanges)
	response := application.newWebAuditChangeExecutor()(ctx, web.AuditChangeApplyRequest{
		Changes: []web.AuditQueuedChange{{ID: "first", Kind: web.AuditChangeKindCommitChanges, Path: repository}},
	})
	require.Len(t, response.Results, 1)
	require.Equal(t, "succeeded", response.Results[0].Status, response.Results[0].Error)
	require.Contains(t, client.lastRequest.Messages[1].Content, "+first tracked content")
	require.Equal(t, "first-release\n", runGitCommandOutput(t, repository, "branch", "--show-current"))
	require.Equal(t, "first tracked content\n", runGitCommandOutput(t, repository, "show", "HEAD:notes.txt"))
	require.Empty(t, runGitCommandOutput(t, repository, "status", "--short"))
}

func TestWebAuditChangelogRequiresVerifiedDefaultBranch(t *testing.T) {
	repository := createTestRepository(t, filepath.Join(t.TempDir(), "repository"))
	application := NewApplication()
	executor, _, err := application.webGitDependencies()
	require.NoError(t, err)
	require.Error(t, validateWebAuditChangelogEligibility(context.Background(), executor, repository))
}

func TestWebAuditDeletePreservesLiteralPath(t *testing.T) {
	root := t.TempDir()
	plain := filepath.Join(root, "repository")
	selected := filepath.Join(root, "repository ")
	require.NoError(t, os.Mkdir(plain, 0o755))
	require.NoError(t, os.Mkdir(selected, 0o755))
	response := NewApplication().newWebAuditChangeExecutor()(context.Background(), web.AuditChangeApplyRequest{
		Changes: []web.AuditQueuedChange{{ID: "delete", Kind: web.AuditChangeKindDeleteFolder, Path: selected, ConfirmDelete: true}},
	})
	require.Empty(t, response.Error)
	require.Len(t, response.Results, 1)
	require.Equal(t, selected, response.Results[0].Path)
	require.Equal(t, "succeeded", response.Results[0].Status, response.Results[0].Error)
	require.NoDirExists(t, selected)
	require.DirExists(t, plain)
}

func TestWebRepositoryPathsPreserveLiteralIdentity(t *testing.T) {
	root := filepath.Join(canonicalPath(t, t.TempDir()), " scope ")
	require.NoError(t, os.Mkdir(root, 0o755))
	paths := make([]string, 0, 3)
	for _, name := range []string{" repository", "repository", "repository "} {
		paths = append(paths, createTestRepository(t, filepath.Join(root, name)))
	}
	application := NewApplication()
	listing := application.newWebDirectoryBrowser()(context.Background(), root)
	require.Empty(t, listing.Error)
	require.Equal(t, root, listing.Path)
	require.Len(t, listing.Folders, len(paths))
	identifiers := make(map[string]bool)
	for index, path := range paths {
		folder := listing.Folders[index]
		require.Equal(t, path, folder.Path)
		require.Equal(t, filepath.Base(path), folder.Name)
		require.NotNil(t, folder.Repository)
		require.Equal(t, path, folder.Repository.Path)
		require.Equal(t, filepath.Base(path), folder.Repository.Name)
		require.False(t, identifiers[folder.Repository.ID])
		identifiers[folder.Repository.ID] = true
	}
	catalog := application.repositoryCatalog(context.Background(), paths)
	require.Empty(t, catalog.Error)
	require.Equal(t, paths, catalog.LaunchRoots)
	require.Equal(t, root, catalog.LaunchPath)
	require.Len(t, catalog.Repositories, len(paths))
	for index, path := range paths {
		require.Equal(t, path, catalog.Repositories[index].Path)
	}
	withWorkingDirectory(t, paths[2], func() {
		scope, err := application.webRepositoryScope(context.Background(), nil)
		require.NoError(t, err)
		require.Equal(t, paths[2], scope.ExplorerRoot)
		require.Equal(t, webLaunchModeCurrentRepositoryConstant, scope.LaunchMode)
	})
	inspection := application.newWebAuditInspector()(context.Background(), web.AuditInspectionRequest{Roots: paths, IncludeAll: true})
	require.Empty(t, inspection.Error)
	require.Equal(t, paths, inspection.Roots)
	require.Len(t, inspection.Rows, len(paths))
	for index, path := range paths {
		require.Equal(t, path, inspection.Rows[index].Path)
		require.Equal(t, filepath.Base(path), inspection.Rows[index].FolderName)
	}
}
