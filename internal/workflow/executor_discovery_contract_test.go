package workflow

import (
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
