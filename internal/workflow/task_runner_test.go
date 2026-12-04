package workflow

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/githubcli"
	"github.com/tyemirov/gix/internal/gitrepo"
	"github.com/tyemirov/gix/internal/repos/filesystem"
)

type noopGitExecutor struct{}

type emptyDiscoverer struct{}

func (noopGitExecutor) ExecuteGit(_ context.Context, _ execshell.CommandDetails) (execshell.ExecutionResult, error) {
	return execshell.ExecutionResult{}, nil
}

func (noopGitExecutor) ExecuteGitHubCLI(_ context.Context, _ execshell.CommandDetails) (execshell.ExecutionResult, error) {
	return execshell.ExecutionResult{}, nil
}

func (emptyDiscoverer) DiscoverRepositories(_ []string) ([]string, error) {
	return []string{}, nil
}

func TestTaskRunnerRunSkipsWithoutTasks(testInstance *testing.T) {
	runner := NewTaskRunner(Dependencies{})
	outcome, err := runner.Run(context.Background(), []string{"/tmp"}, nil, RuntimeOptions{})
	require.NoError(testInstance, err)
	require.Zero(testInstance, outcome.RepositoryCount)
}

func TestTaskRunnerRunWithTasksNoRepositories(testInstance *testing.T) {
	executor := noopGitExecutor{}
	repositoryManager, managerError := gitrepo.NewRepositoryManager(executor)
	require.NoError(testInstance, managerError)

	gitHubClient, clientError := githubcli.NewClient(executor)
	require.NoError(testInstance, clientError)

	dependencies := Dependencies{
		RepositoryDiscoverer: emptyDiscoverer{},
		GitExecutor:          executor,
		RepositoryManager:    repositoryManager,
		GitHubClient:         gitHubClient,
		Output:               io.Discard,
		Errors:               io.Discard,
	}

	runner := NewTaskRunner(dependencies)

	definitions := []TaskDefinition{{
		Name:    "Update Remote",
		Actions: []TaskActionDefinition{{Type: taskActionCanonicalRemote, Options: map[string]any{}}},
		Commit:  TaskCommitDefinition{},
	}}

	outcome, err := runner.Run(context.Background(), []string{"/tmp"}, definitions, RuntimeOptions{})
	require.NoError(testInstance, err)
	require.Equal(testInstance, 0, outcome.RepositoryCount)
}

func TestTaskRunnerRunSkipsGitHubMetadataRequirement(testInstance *testing.T) {
	executor := noopGitExecutor{}
	repositoryManager, managerError := gitrepo.NewRepositoryManager(executor)
	require.NoError(testInstance, managerError)

	dependencies := Dependencies{
		RepositoryDiscoverer: emptyDiscoverer{},
		GitExecutor:          executor,
		RepositoryManager:    repositoryManager,
		Output:               io.Discard,
		Errors:               io.Discard,
	}

	runner := NewTaskRunner(dependencies)

	definitions := []TaskDefinition{{
		Name:    "Update Remote",
		Actions: []TaskActionDefinition{{Type: taskActionCanonicalRemote, Options: map[string]any{}}},
		Commit:  TaskCommitDefinition{},
	}}

	outcome, err := runner.Run(
		context.Background(),
		[]string{"/tmp"},
		definitions,
		RuntimeOptions{SkipRepositoryMetadata: true},
	)
	require.NoError(testInstance, err)
	require.Equal(testInstance, 0, outcome.RepositoryCount)
}

func TestTaskRunnerRunExactVerifiesAndExecutesOnlySelectedWorktrees(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "parent")
	child := filepath.Join(parent, "child")
	for _, path := range []string{parent, child} {
		output, err := exec.Command("git", "init", "--initial-branch=main", path).CombinedOutput()
		require.NoError(t, err, string(output))
	}
	subdirectory, err := os.MkdirTemp(parent, "selected-")
	require.NoError(t, err)
	gitExecutor, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
	require.NoError(t, err)
	manager, err := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, err)
	runner := NewTaskRunner(Dependencies{
		GitExecutor: gitExecutor, RepositoryManager: manager,
		FileSystem: filesystem.OSFileSystem{}, Output: io.Discard, Errors: io.Discard,
	})
	definitions := []TaskDefinition{{
		Name:  "write a marker",
		Steps: []TaskExecutionStep{TaskExecutionStepFilesApply},
		Files: []TaskFileDefinition{{PathTemplate: "marker.txt", ContentTemplate: "written"}},
	}}

	_, err = runner.RunExact(t.Context(), []string{parent, subdirectory}, definitions, RuntimeOptions{})
	require.ErrorContains(t, err, "Git worktree root")
	require.NoFileExists(t, filepath.Join(parent, "marker.txt"))
	require.NoFileExists(t, filepath.Join(subdirectory, "marker.txt"))

	outcome, err := runner.RunExact(t.Context(), []string{parent}, definitions, RuntimeOptions{})
	require.NoError(t, err)
	require.Equal(t, 1, outcome.RepositoryCount)
	require.FileExists(t, filepath.Join(parent, "marker.txt"))
	require.NoFileExists(t, filepath.Join(child, "marker.txt"))
}
