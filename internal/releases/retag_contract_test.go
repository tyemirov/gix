package releases

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tyemirov/gix/internal/execshell"
)

type retagContractExecutor struct {
	commands       [][]string
	failReference  string
	failPush       bool
	signingEnabled bool
	signedOriginal bool
}

func (executor *retagContractExecutor) ExecuteGit(_ context.Context, command execshell.CommandDetails) (execshell.ExecutionResult, error) {
	executor.commands = append(executor.commands, command.Arguments)
	if command.Arguments[0] == "rev-parse" && executor.failReference != "" && strings.Contains(strings.Join(command.Arguments, " "), executor.failReference) {
		return execshell.ExecutionResult{}, errors.New("missing target")
	}
	if command.Arguments[0] == "push" && executor.failPush {
		return execshell.ExecutionResult{}, errors.New("publication rejected")
	}
	switch command.Arguments[0] {
	case "config":
		if executor.signingEnabled {
			return execshell.ExecutionResult{StandardOutput: "true\n"}, nil
		}
		return execshell.ExecutionResult{}, execshell.CommandFailedError{Result: execshell.ExecutionResult{ExitCode: 1}}
	case "cat-file":
		if executor.signedOriginal {
			return execshell.ExecutionResult{StandardOutput: "object old\ntype commit\ntag v1.0.0\n\nmessage\n-----BEGIN PGP SIGNATURE-----\nsignature\n-----END PGP SIGNATURE-----\n"}, nil
		}
		return execshell.ExecutionResult{StandardOutput: "object old\ntype commit\ntag v1.0.0\n\nmessage\n"}, nil
	case "ls-remote":
		return execshell.ExecutionResult{}, nil
	case "var":
		return execshell.ExecutionResult{StandardOutput: "Test User <test@example.com> 1234567890 +0000\n"}, nil
	}
	return execshell.ExecutionResult{StandardOutput: strings.Repeat("1", 40) + "\n"}, nil
}

func TestRetagPreservesSigningRequirementsBeforeMutation(t *testing.T) {
	for _, scenario := range []struct {
		name                           string
		signingEnabled, signedOriginal bool
	}{
		{name: "configured signing", signingEnabled: true},
		{name: "signed original object", signedOriginal: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			executor := &retagContractExecutor{signingEnabled: scenario.signingEnabled, signedOriginal: scenario.signedOriginal}
			service, err := NewService(ServiceDependencies{GitExecutor: executor})
			require.NoError(t, err)
			_, err = service.Retag(context.Background(), RetagOptions{RepositoryPath: t.TempDir(), Mappings: []RetagMapping{{TagName: "v1.0.0", TargetReference: "main"}}})
			require.ErrorContains(t, err, "sign")
			for _, command := range executor.commands {
				require.NotContains(t, []string{"mktag", "update-ref", "push"}, command[0])
			}
		})
	}
}

func (*retagContractExecutor) ExecuteGitHubCLI(context.Context, execshell.CommandDetails) (execshell.ExecutionResult, error) {
	return execshell.ExecutionResult{}, nil
}

func TestRetagResolvesEveryTargetBeforeMutation(t *testing.T) {
	executor := &retagContractExecutor{failReference: "missing"}
	service, err := NewService(ServiceDependencies{GitExecutor: executor})
	require.NoError(t, err)
	results, err := service.Retag(context.Background(), RetagOptions{RepositoryPath: t.TempDir(), Mappings: []RetagMapping{{TagName: "v1.0.0", TargetReference: "main"}, {TagName: "v1.0.1", TargetReference: "missing"}}})
	require.Error(t, err)
	require.Empty(t, results)
	for _, command := range executor.commands {
		require.Contains(t, []string{"config", "check-ref-format", "rev-parse", "show-ref", "cat-file"}, command[0])
	}
}

func TestRetagRetainsLocalTagThroughReplacementAndReportsPendingPublication(t *testing.T) {
	executor := &retagContractExecutor{failPush: true}
	service, err := NewService(ServiceDependencies{GitExecutor: executor})
	require.NoError(t, err)
	results, err := service.Retag(context.Background(), RetagOptions{RepositoryPath: t.TempDir(), Mappings: []RetagMapping{{TagName: "v1.0.0", TargetReference: "main"}}})
	require.Error(t, err)
	require.Len(t, results, 1, "the local tag update must remain observable after rejected publication")
	for _, command := range executor.commands {
		require.NotEqual(t, "tag -d", strings.Join(command[:min(2, len(command))], " "))
	}
}

func TestRetagReportsUnattemptedMappingsAfterPublicationFailure(t *testing.T) {
	executor := &retagContractExecutor{failPush: true}
	service, err := NewService(ServiceDependencies{GitExecutor: executor})
	require.NoError(t, err)
	results, err := service.Retag(context.Background(), RetagOptions{RepositoryPath: t.TempDir(), Mappings: []RetagMapping{{TagName: "v1.0.0", TargetReference: "main"}, {TagName: "v1.0.1", TargetReference: "main"}}})
	require.Error(t, err)
	require.Len(t, results, 2)
	require.True(t, results[0].LocalUpdated)
	require.False(t, results[0].Published)
	require.False(t, results[1].LocalUpdated)
	require.False(t, results[1].Published)
}
