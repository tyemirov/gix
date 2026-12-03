package releases

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tyemirov/gix/internal/execshell"
)

type retagGitBoundary struct {
	*execshell.ShellExecutor
	beforeUpdate    func()
	afterInspection func(execshell.CommandDetails, execshell.ExecutionResult)
}

func (boundary retagGitBoundary) ExecuteGit(ctx context.Context, details execshell.CommandDetails) (execshell.ExecutionResult, error) {
	if details.Arguments[0] == "update-ref" && boundary.beforeUpdate != nil {
		boundary.beforeUpdate()
	}
	result, err := boundary.ShellExecutor.ExecuteGit(ctx, details)
	if err == nil && details.Arguments[0] == "ls-remote" && boundary.afterInspection != nil {
		boundary.afterInspection(details, result)
	}
	return result, err
}

func newRetagFixtureGit(t *testing.T) (*execshell.ShellExecutor, func(string, ...string) string) {
	t.Helper()
	git, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
	require.NoError(t, err)
	runGit := func(directory string, arguments ...string) string {
		t.Helper()
		result, err := git.ExecuteGit(t.Context(), execshell.CommandDetails{WorkingDirectory: directory, Arguments: arguments})
		require.NoError(t, err)
		return strings.TrimSuffix(result.StandardOutput, "\n")
	}
	return git, runGit
}

func TestRetagPreservesTagTargetOfSymbolicAlias(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, scenario := range []struct {
		name                  string
		installAfterPreflight bool
	}{
		{name: "existing symbolic tag"},
		{name: "tag becomes symbolic after preflight", installAfterPreflight: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root := t.TempDir()
			local := filepath.Join(root, "local")
			remote := filepath.Join(root, "remote.git")
			git, runGit := newRetagFixtureGit(t)
			runGit(root, "init", "--bare", remote)
			runGit(root, "init", "--initial-branch=main", local)
			runGit(local, "config", "user.name", "Test User")
			runGit(local, "config", "user.email", "test@example.com")
			runGit(local, "commit", "--allow-empty", "-m", "initial")
			runGit(local, "tag", "-a", "canonical", "-m", "original tag")
			canonicalOID := runGit(local, "rev-parse", "refs/tags/canonical")
			runGit(local, "remote", "add", "origin", remote)
			runGit(local, "commit", "--allow-empty", "-m", "new head")

			boundary := retagGitBoundary{ShellExecutor: git}
			switched := false
			if scenario.installAfterPreflight {
				runGit(local, "update-ref", "refs/tags/alias", canonicalOID)
				boundary.beforeUpdate = func() {
					runGit(local, "symbolic-ref", "refs/tags/alias", "refs/tags/canonical")
					switched = true
				}
			} else {
				runGit(local, "symbolic-ref", "refs/tags/alias", "refs/tags/canonical")
			}
			service, err := NewService(ServiceDependencies{GitExecutor: boundary})
			require.NoError(t, err)
			results, err := service.Retag(t.Context(), RetagOptions{
				RepositoryPath: local, Mappings: []RetagMapping{{TagName: "alias", TargetReference: "main"}},
			})
			require.Equal(t, canonicalOID, runGit(local, "rev-parse", "refs/tags/canonical"))
			if scenario.installAfterPreflight {
				require.True(t, switched)
			} else {
				require.ErrorContains(t, err, "symbolic")
				require.Empty(t, results)
				require.Equal(t, "refs/tags/canonical", runGit(local, "symbolic-ref", "refs/tags/alias"))
				require.Empty(t, runGit(remote, "tag", "--list"))
			}
		})
	}
}

func TestRetagBindsInspectionAndPublicationToVerifiedEndpoint(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "retag.fixture")
	t.Setenv("GIT_CONFIG_VALUE_0", "inherited")
	root := t.TempDir()
	local := filepath.Join(root, "local")
	inspected := filepath.Join(root, "inspected remote.git")
	other := filepath.Join(root, "other remote.git")
	git, runGit := newRetagFixtureGit(t)
	runGit(root, "init", "--bare", inspected)
	runGit(root, "init", "--bare", other)
	runGit(root, "init", "--initial-branch=main", local)
	runGit(local, "config", "user.name", "Test User")
	runGit(local, "config", "user.email", "test@example.com")
	runGit(local, "commit", "--allow-empty", "-m", "initial")
	runGit(local, "tag", "-a", "v1", "-m", "original tag")
	previousTag := runGit(local, "rev-parse", "refs/tags/v1")
	runGit(local, "push", inspected, "refs/tags/v1", "HEAD:refs/tags/inspection-marker")
	runGit(local, "push", other, "refs/tags/v1")
	runGit(local, "commit", "--allow-empty", "-m", "new head")
	target := runGit(local, "rev-parse", "HEAD")

	const configuredURL = "retag-fixture://selected"
	runGit(local, "remote", "add", "origin", configuredURL)
	runGit(local, "remote", "set-url", "--push", "origin", configuredURL)
	runGit(local, "config", "--add", "url."+inspected+".insteadOf", configuredURL)
	runGit(local, "config", "--add", "url."+other+".insteadOf", inspected)
	runGit(local, "config", "--add", "url."+other+".pushInsteadOf", "gix-retag-pin://")
	require.Equal(t, inspected, runGit(local, "remote", "get-url", "origin"))
	require.Equal(t, inspected, runGit(local, "remote", "get-url", "--push", "origin"))

	retargeted := false
	boundary := retagGitBoundary{ShellExecutor: git, afterInspection: func(details execshell.CommandDetails, result execshell.ExecutionResult) {
		require.Contains(t, result.StandardOutput, "\trefs/tags/inspection-marker\n")
		require.NotContains(t, strings.Join(details.Arguments, " "), inspected)
		require.Equal(t, []string{inspected}, details.FailureOutputRedactions)
		inherited, err := git.ExecuteGit(t.Context(), execshell.CommandDetails{
			WorkingDirectory: local, EnvironmentVariables: details.EnvironmentVariables, Arguments: []string{"config", "--get", "retag.fixture"},
		})
		require.NoError(t, err)
		require.Equal(t, "inherited\n", inherited.StandardOutput)
		runGit(local, "remote", "set-url", "--push", "origin", other)
		retargeted = true
	}}
	service, err := NewService(ServiceDependencies{GitExecutor: boundary})
	require.NoError(t, err)
	results, err := service.Retag(t.Context(), RetagOptions{
		RepositoryPath: local, Mappings: []RetagMapping{{TagName: "v1", TargetReference: "main"}},
	})
	require.True(t, retargeted)
	require.Equal(t, previousTag, runGit(other, "rev-parse", "refs/tags/v1"))
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.True(t, results[0].Published)
	require.Equal(t, target, runGit(inspected, "rev-parse", "refs/tags/v1^{commit}"))
	require.Equal(t, other, runGit(local, "remote", "get-url", "--push", "origin"))
	require.Equal(t, "origin", runGit(local, "remote"))
}
