package workflow

import (
	"bytes"
	"context"
	"errors"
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
	"github.com/tyemirov/gix/internal/repos/discovery"
	"github.com/tyemirov/gix/internal/repos/filesystem"
	"github.com/tyemirov/gix/internal/repos/shared"
)

type ignoreInspectionFailureExecutor struct {
	shared.GitExecutor
}

func (executor ignoreInspectionFailureExecutor) ExecuteGit(ctx context.Context, command execshell.CommandDetails) (execshell.ExecutionResult, error) {
	if len(command.Arguments) > 0 && command.Arguments[0] == "check-ignore" {
		return execshell.ExecutionResult{}, errors.New("ignore inspection unavailable")
	}
	return executor.GitExecutor.ExecuteGit(ctx, command)
}

func TestLocalWorkflowPreservesIgnoredRepositoryBoundary(t *testing.T) {
	for _, name := range []string{"ignored_subtree", "explicit_ignored_root", "ignore_inspection_failure"} {
		t.Run(name, func(t *testing.T) {
			failure := name == "ignore_inspection_failure"
			root := filepath.Join(t.TempDir(), "application")
			ignored := filepath.Join(root, "build", "cache")
			ignoredChild := filepath.Join(ignored, "dependency")
			visible := filepath.Join(root, "build", "cache-visible")
			visibleChild := filepath.Join(visible, "dependency")
			for _, repository := range []string{root, ignored, ignoredChild, visible, visibleChild} {
				command := exec.Command("git", "init", "--initial-branch=master", repository)
				output, err := command.CombinedOutput()
				require.NoError(t, err, string(output))
			}
			ignore, err := os.Create(filepath.Join(root, ".gitignore"))
			require.NoError(t, err)
			_, err = io.WriteString(ignore, "build/cache/\n")
			require.NoError(t, err)
			require.NoError(t, ignore.Close())

			realExecutor, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
			require.NoError(t, err)
			var gitExecutor shared.GitExecutor = realExecutor
			if failure {
				gitExecutor = ignoreInspectionFailureExecutor{GitExecutor: realExecutor}
			}
			manager, err := gitrepo.NewRepositoryManager(gitExecutor)
			require.NoError(t, err)
			operation, err := buildTaskOperation(map[string]any{"tasks": []any{map[string]any{
				"name": "write local marker", "ensure_clean": false,
				"steps": []string{"files.apply"},
				"files": []any{map[string]any{"path": "marker.txt", "content": "workflow executed"}},
			}}})
			require.NoError(t, err)
			executor := NewExecutor([]Operation{operation}, Dependencies{
				RepositoryDiscoverer: discovery.NewFilesystemRepositoryDiscoverer(),
				GitExecutor:          gitExecutor, RepositoryManager: manager,
				FileSystem: filesystem.OSFileSystem{}, Output: io.Discard, Errors: io.Discard,
				DisableWorkflowLogging: true,
			})
			require.False(t, RequiresRepositoryMetadata(executor.nodes))
			roots := []string{root}
			if name == "explicit_ignored_root" {
				roots = append(roots, ignored)
			}
			outcome, err := executor.Execute(context.Background(), roots, RuntimeOptions{IncludeNestedRepositories: true})
			if failure {
				require.ErrorContains(t, err, "ignore inspection unavailable")
				for _, repository := range []string{root, ignored, ignoredChild, visible, visibleChild} {
					_, statError := os.Stat(filepath.Join(repository, "marker.txt"))
					require.ErrorIs(t, statError, os.ErrNotExist)
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, 3, outcome.RepositoryCount)
			require.Equal(t, 3, outcome.ReporterSummaryData.TotalRepositories)
			for _, repository := range []string{root, visible, visibleChild} {
				content, err := os.ReadFile(filepath.Join(repository, "marker.txt"))
				require.NoError(t, err)
				require.Equal(t, "workflow executed", string(content))
			}
			for _, repository := range []string{ignored, ignoredChild} {
				_, statError := os.Stat(filepath.Join(repository, "marker.txt"))
				require.ErrorIs(t, statError, os.ErrNotExist)
			}
		})
	}
}

func TestLocalWorkflowProbesDiscoveredWorktreesBeforeWriting(t *testing.T) {
	root := t.TempDir()
	valid := filepath.Join(root, "valid ")
	command := exec.Command("git", "init", "--initial-branch=main", valid)
	output, err := command.CombinedOutput()
	require.NoError(t, err, string(output))

	gitExecutor, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
	require.NoError(t, err)
	manager, err := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, err)
	operation, err := buildTaskOperation(map[string]any{"tasks": []any{map[string]any{
		"name": "write marker", "ensure_clean": false,
		"steps": []string{"files.apply"},
		"files": []any{map[string]any{"path": "marker.txt", "content": "workflow executed"}},
	}}})
	require.NoError(t, err)
	executor := NewExecutor([]Operation{operation}, Dependencies{
		RepositoryDiscoverer: discovery.NewFilesystemRepositoryDiscoverer(),
		GitExecutor:          gitExecutor, RepositoryManager: manager,
		FileSystem: filesystem.OSFileSystem{}, Output: io.Discard, Errors: io.Discard,
		DisableWorkflowLogging: true,
	})

	t.Run("valid repository executes without a forge resolver", func(t *testing.T) {
		outcome, err := executor.Execute(context.Background(), []string{root}, RuntimeOptions{})
		require.NoError(t, err)
		require.Equal(t, 1, outcome.RepositoryCount)
		content, err := os.ReadFile(filepath.Join(valid, "marker.txt"))
		require.NoError(t, err)
		require.Equal(t, "workflow executed", string(content))
		require.NoError(t, os.Remove(filepath.Join(valid, "marker.txt")))
	})

	t.Run("explicit subdirectory in a valid worktree", func(t *testing.T) {
		subdirectory, err := os.MkdirTemp(valid, "selected-")
		require.NoError(t, err)
		outcome, err := executor.Execute(context.Background(), []string{subdirectory}, RuntimeOptions{})
		require.NoError(t, err)
		require.Equal(t, 1, outcome.RepositoryCount)
		content, err := os.ReadFile(filepath.Join(subdirectory, "marker.txt"))
		require.NoError(t, err)
		require.Equal(t, "workflow executed", string(content))
	})

	stale, err := os.MkdirTemp(valid, "stale-")
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(stale, ".git"), os.ModePerm))
	for _, scope := range []struct{ name, root string }{
		{"discovered stale Git marker", root},
		{"explicit stale Git marker", stale},
	} {
		t.Run(scope.name, func(t *testing.T) {
			outcome, err := executor.Execute(context.Background(), []string{scope.root}, RuntimeOptions{})
			for _, repository := range []string{stale, valid} {
				_, statError := os.Stat(filepath.Join(repository, "marker.txt"))
				require.ErrorIs(t, statError, os.ErrNotExist, "%s (discovered: %d, execution error: %v)", repository, outcome.RepositoryCount, err)
			}
			require.ErrorContains(t, err, stale)
			require.ErrorContains(t, err, "repository probe")
		})
	}
}

func TestExecutorResolvesMetadataForExplicitSubdirectory(t *testing.T) {
	for _, scenario := range []struct {
		name          string
		remote        string
		skipMetadata  bool
		wantRepo      string
		wantResolvers []string
		moreScopes    bool
	}{
		{
			name:   "supported owner supplies metadata and preserves the selected directory",
			remote: "https://github.com/original/project.git", wantRepo: "canonical/project@trunk",
			wantResolvers: []string{"original/project"}, moreScopes: true,
		},
		{
			name:   "excluded owner skips the dependent operation",
			remote: "https://gitlab.com/original/project.git",
		},
		{
			name:   "explicit metadata bypass uses Git facts in the selected directory",
			remote: "https://github.com/original/project.git", skipMetadata: true, wantRepo: "original/project@local-default",
		},
		{
			name:   "explicit metadata bypass preserves the owner exclusion",
			remote: "https://gitlab.com/original/project.git", skipMetadata: true,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "owner ")
			for _, arguments := range [][]string{
				{"init", "--initial-branch=main", root},
				{"-C", root, "remote", "add", "origin", scenario.remote},
				{"-C", root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/local-default"},
			} {
				output, err := exec.Command("git", arguments...).CombinedOutput()
				require.NoError(t, err, string(output))
			}
			selected, err := os.MkdirTemp(root, "selected-")
			require.NoError(t, err)
			selections := []string{selected}
			if scenario.moreScopes {
				otherSelection, err := os.MkdirTemp(root, "other-selection-")
				require.NoError(t, err)
				selections = append(selections, otherSelection)
			}
			gitExecutor, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
			require.NoError(t, err)
			execution := &scopedWorkflowCommandExecutor{ShellExecutor: gitExecutor}
			manager, err := gitrepo.NewRepositoryManager(execution)
			require.NoError(t, err)
			operation, err := buildCommandRunOperation(map[string]any{
				"command":           []string{"echo", `{{ .Repository.FullName }}@{{ .Repository.DefaultBranch }}`},
				"working_directory": `{{ .Repository.Path }}`,
			})
			require.NoError(t, err)
			resolver := &scopedWorkflowMetadataResolver{}
			var metadataResolver shared.GitHubMetadataResolver
			if !scenario.skipMetadata {
				metadataResolver = resolver
			}
			var workflowOutput bytes.Buffer
			executor := NewExecutor([]Operation{operation}, Dependencies{
				RepositoryDiscoverer: discovery.NewFilesystemRepositoryDiscoverer(),
				GitExecutor:          execution, RepositoryManager: manager, GitHubMetadataResolver: metadataResolver,
				Output: &workflowOutput, Errors: io.Discard, HumanReadableLogging: true,
				ReporterOptions: []shared.ReporterOption{shared.WithEventFormatter(NewWorkflowYAMLFormatter())},
			})
			outcome, err := executor.Execute(context.Background(), selections, RuntimeOptions{SkipRepositoryMetadata: scenario.skipMetadata})
			require.NoError(t, err)
			require.Equal(t, scenario.wantResolvers, resolver.requestedRepositories)
			if scenario.wantRepo == "" {
				require.Empty(t, execution.commands)
				require.Zero(t, outcome.RepositoryCount)
				require.Equal(t, 1, outcome.ReporterSummaryData.StepOutcomeCounts[workflowDiscoveryStepNameConstant]["skipped"])
				require.Contains(t, workflowOutput.String(), "owning worktree has no GitHub inspection")
				return
			}
			require.Equal(t, len(selections), outcome.RepositoryCount)
			var expectedCommands []execshell.ShellCommand
			for _, path := range selections {
				expectedCommands = append(expectedCommands, execshell.ShellCommand{Name: "echo", Details: execshell.CommandDetails{
					Arguments: []string{scenario.wantRepo}, WorkingDirectory: path,
				}})
			}
			require.Equal(t, expectedCommands, execution.commands)
		})
	}
}

func TestExecutorRejectsStaleDiscoveredWorktreeWithMetadata(t *testing.T) {
	root := t.TempDir()
	for _, arguments := range [][]string{
		{"init", "--initial-branch=main", root},
		{"-C", root, "remote", "add", "origin", "https://github.com/original/project.git"},
	} {
		output, err := exec.Command("git", arguments...).CombinedOutput()
		require.NoError(t, err, string(output))
	}
	stale, err := os.MkdirTemp(root, "stale-")
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(stale, ".git"), os.ModePerm))
	gitExecutor, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
	require.NoError(t, err)
	manager, err := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, err)
	operation, err := buildTaskOperation(map[string]any{"tasks": []any{map[string]any{
		"name": "write owner", "ensure_clean": false,
		"steps": []string{"files.apply"},
		"files": []any{map[string]any{"path": "owner.txt", "content": `{{ .Repository.FullName }}`}},
	}}})
	require.NoError(t, err)
	executor := NewExecutor([]Operation{operation}, Dependencies{
		RepositoryDiscoverer: discovery.NewFilesystemRepositoryDiscoverer(),
		GitExecutor:          gitExecutor, RepositoryManager: manager, GitHubMetadataResolver: &scopedWorkflowMetadataResolver{},
		FileSystem: filesystem.OSFileSystem{}, Output: io.Discard, Errors: io.Discard,
	})
	_, err = executor.Execute(context.Background(), []string{root}, RuntimeOptions{})
	for _, repository := range []string{stale, root} {
		_, statError := os.Stat(filepath.Join(repository, "owner.txt"))
		require.ErrorIs(t, statError, os.ErrNotExist, "%s (execution error: %v)", repository, err)
	}
	require.ErrorContains(t, err, stale)
	require.ErrorContains(t, err, "repository probe")
}

func TestExecutorExecuteExactRefreshesRenamedCheckoutWithoutDiscoveringChildren(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	parent := filepath.Join(root, "before")
	child := filepath.Join(parent, "child")
	for _, arguments := range [][]string{
		{"init", "--initial-branch=main", parent},
		{"init", "--initial-branch=main", child},
		{"-C", parent, "remote", "add", "origin", "https://github.com/owner/after.git"},
		{"-C", child, "remote", "add", "origin", "https://github.com/malformed"},
	} {
		output, err := exec.Command("git", arguments...).CombinedOutput()
		require.NoError(t, err, string(output))
	}
	gitExecutor, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
	require.NoError(t, err)
	manager, err := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, err)
	executor := NewExecutor([]Operation{&RenameOperation{}}, Dependencies{
		RepositoryDiscoverer: discovery.NewFilesystemRepositoryDiscoverer(),
		GitExecutor:          gitExecutor, RepositoryManager: manager,
		FileSystem: filesystem.OSFileSystem{}, Output: io.Discard, Errors: io.Discard,
	})

	outcome, err := executor.ExecuteExact(t.Context(), []string{parent}, RuntimeOptions{
		AssumeYes: true, SkipRepositoryMetadata: true,
	})
	require.NoError(t, err)
	require.Equal(t, 1, outcome.RepositoryCount)
	require.NoDirExists(t, parent)
	require.DirExists(t, filepath.Join(root, "after", "child"))
}

type scopedWorkflowCommandExecutor struct {
	*execshell.ShellExecutor
	commands []execshell.ShellCommand
}

func (executor *scopedWorkflowCommandExecutor) Execute(_ context.Context, command execshell.ShellCommand) (execshell.ExecutionResult, error) {
	executor.commands = append(executor.commands, command)
	return execshell.ExecutionResult{}, nil
}

type scopedWorkflowMetadataResolver struct {
	requestedRepositories []string
}

func (resolver *scopedWorkflowMetadataResolver) ResolveRepoMetadata(_ context.Context, repository string) (githubcli.RepositoryMetadata, error) {
	resolver.requestedRepositories = append(resolver.requestedRepositories, repository)
	return githubcli.RepositoryMetadata{NameWithOwner: "canonical/project", DefaultBranch: "trunk"}, nil
}
