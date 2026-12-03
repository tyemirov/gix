package tests

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/releases"
	"github.com/tyemirov/gix/internal/repos/shared"
	"go.uber.org/zap"
)

type retagBoundaryExecutor struct {
	shared.GitExecutor
	failCommand string
}

func (executor retagBoundaryExecutor) ExecuteGit(ctx context.Context, details execshell.CommandDetails) (execshell.ExecutionResult, error) {
	if details.Arguments[0] == executor.failCommand {
		return execshell.ExecutionResult{}, errors.New("injected retag boundary rejection")
	}
	return executor.GitExecutor.ExecuteGit(ctx, details)
}

func TestRetagPreservesTagObjectsAcrossPartialFailures(t *testing.T) {
	for _, scenario := range []struct {
		name               string
		failCommand        string
		invalidLaterTarget bool
		wantLocalUpdate    bool
	}{
		{name: "all targets resolved first", invalidLaterTarget: true},
		{name: "object creation rejection", failCommand: "mktag"},
		{name: "publication rejection retains local result", failCommand: "push", wantLocalUpdate: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root := t.TempDir()
			repository := filepath.Join(root, "repository ")
			remote := filepath.Join(root, "remote.git")
			runGitWithDir(t, root, "init", "--bare", remote)
			runGitWithDir(t, root, "init", "--initial-branch=main", repository)
			configureGitIdentity(t, repository)
			runGit(t, repository, "config", "tag.gpgSign", "false")
			require.NoError(t, os.WriteFile(filepath.Join(repository, "README.md"), []byte("initial\n"), 0o644))
			runGit(t, repository, "add", "README.md")
			runGit(t, repository, "commit", "-m", "initial")
			runGit(t, repository, "tag", "-a", "v1.0.0", "-m", "original annotated tag")
			runGit(t, repository, "remote", "add", "origin", remote)
			runGit(t, repository, "push", "origin", "main", "refs/tags/v1.0.0")
			original := strings.TrimSpace(runGit(t, repository, "rev-parse", "refs/tags/v1.0.0"))
			runGit(t, repository, "commit", "--allow-empty", "-m", "next source")
			target := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))
			executor, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
			require.NoError(t, err)
			service, err := releases.NewService(releases.ServiceDependencies{GitExecutor: retagBoundaryExecutor{GitExecutor: executor, failCommand: scenario.failCommand}})
			require.NoError(t, err)
			mappings := []releases.RetagMapping{{TagName: "v1.0.0", TargetReference: "main"}}
			if scenario.invalidLaterTarget {
				mappings = append(mappings, releases.RetagMapping{TagName: "v1.0.1", TargetReference: "missing-source"})
			}
			results, err := service.Retag(context.Background(), releases.RetagOptions{RepositoryPath: repository, RemoteName: "origin", Mappings: mappings})
			require.Error(t, err)
			local := strings.TrimSpace(runGit(t, repository, "rev-parse", "refs/tags/v1.0.0"))
			require.Equal(t, original, strings.TrimSpace(runGit(t, remote, "rev-parse", "refs/tags/v1.0.0")))
			if scenario.wantLocalUpdate {
				require.NotEqual(t, original, local)
				require.Equal(t, target, strings.TrimSpace(runGit(t, repository, "rev-parse", "v1.0.0^{commit}")))
				require.Len(t, results, 1)
				require.Equal(t, original, results[0].PreviousTagObject)
				require.True(t, results[0].LocalUpdated)
				require.False(t, results[0].Published)
			} else {
				require.Equal(t, original, local)
			}
		})
	}
}
