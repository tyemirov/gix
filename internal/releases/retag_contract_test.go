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
	commands        [][]string
	failReference   string
	failPush        bool
	signingEnabled  bool
	signedOriginal  bool
	replaceOriginal bool
	remoteTags      string
	missingTag      string
	fetchURLs       string
	pushURLs        string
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
	case "--no-pager":
		if command.Arguments[3] == "--push" && executor.pushURLs != "" {
			return execshell.ExecutionResult{StandardOutput: executor.pushURLs}, nil
		}
		if command.Arguments[3] == "--all" && executor.fetchURLs != "" {
			return execshell.ExecutionResult{StandardOutput: executor.fetchURLs}, nil
		}
		return execshell.ExecutionResult{StandardOutput: "https://example.test/repository.git\n"}, nil
	case "config":
		if executor.signingEnabled {
			return execshell.ExecutionResult{StandardOutput: "true\n"}, nil
		}
		return execshell.ExecutionResult{}, execshell.CommandFailedError{Result: execshell.ExecutionResult{ExitCode: 1}}
	case "cat-file":
		if executor.signedOriginal && (!executor.replaceOriginal || command.EnvironmentVariables["GIT_NO_REPLACE_OBJECTS"] == "1") {
			return execshell.ExecutionResult{StandardOutput: "object old\ntype commit\ntag v1.0.0\n\nmessage\n-----BEGIN PGP SIGNATURE-----\nsignature\n-----END PGP SIGNATURE-----\n"}, nil
		}
		return execshell.ExecutionResult{StandardOutput: "object old\ntype commit\ntag v1.0.0\n\nmessage\n"}, nil
	case "show-ref":
		if command.Arguments[len(command.Arguments)-1] == "refs/tags/"+executor.missingTag {
			return execshell.ExecutionResult{}, execshell.CommandFailedError{Result: execshell.ExecutionResult{ExitCode: 1}}
		}
	case "symbolic-ref":
		return execshell.ExecutionResult{}, execshell.CommandFailedError{Result: execshell.ExecutionResult{ExitCode: 1}}
	case "ls-remote":
		return execshell.ExecutionResult{StandardOutput: executor.remoteTags}, nil
	case "var":
		return execshell.ExecutionResult{StandardOutput: "Test User <test@example.com> 1234567890 +0000\n"}, nil
	}
	return execshell.ExecutionResult{StandardOutput: strings.Repeat("1", 40) + "\n"}, nil
}

func TestRetagPreservesSigningRequirementsBeforeMutation(t *testing.T) {
	for _, scenario := range []struct {
		name                                            string
		signingEnabled, signedOriginal, replaceOriginal bool
	}{
		{name: "configured signing", signingEnabled: true},
		{name: "signed original object", signedOriginal: true},
		{name: "signed original object with unsigned replacement", signedOriginal: true, replaceOriginal: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			executor := &retagContractExecutor{signingEnabled: scenario.signingEnabled, signedOriginal: scenario.signedOriginal, replaceOriginal: scenario.replaceOriginal}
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
		require.Contains(t, []string{"config", "check-ref-format", "rev-parse", "symbolic-ref", "show-ref", "cat-file"}, command[0])
	}
}

func TestRetagRejectsUninspectedRemoteTagBeforeAnyMutation(t *testing.T) {
	for _, scenario := range []struct {
		name       string
		missingTag string
	}{
		{name: "different exact object despite matching peeled record"},
		{name: "missing local counterpart", missingTag: "v1.0.1"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			localOID := strings.Repeat("1", 40)
			remoteOID := strings.Repeat("2", 40)
			executor := &retagContractExecutor{
				missingTag: scenario.missingTag,
				remoteTags: localOID + "\trefs/tags/v1.0.0\n" + remoteOID + "\trefs/tags/v1.0.1\n" + localOID + "\trefs/tags/v1.0.1^{}\n",
			}
			service, err := NewService(ServiceDependencies{GitExecutor: executor})
			require.NoError(t, err)
			results, err := service.Retag(t.Context(), RetagOptions{
				RepositoryPath: t.TempDir(),
				Mappings:       []RetagMapping{{TagName: "v1.0.0", TargetReference: "main"}, {TagName: "v1.0.1", TargetReference: "main"}},
			})
			require.ErrorContains(t, err, `remote tag "v1.0.1"`)
			require.Empty(t, results)
			for _, command := range executor.commands {
				require.NotContains(t, []string{"mktag", "update-ref", "push"}, command[0])
			}
		})
	}
}

func TestRetagUsesMatchingAndAbsentRemoteTagLeases(t *testing.T) {
	localOID := strings.Repeat("1", 40)
	peeledOID := strings.Repeat("2", 40)
	executor := &retagContractExecutor{remoteTags: localOID + "\trefs/tags/v1.0.0\n" + peeledOID + "\trefs/tags/v1.0.0^{}\n"}
	service, err := NewService(ServiceDependencies{GitExecutor: executor})
	require.NoError(t, err)
	results, err := service.Retag(t.Context(), RetagOptions{
		RepositoryPath: t.TempDir(),
		Mappings:       []RetagMapping{{TagName: "v1.0.0", TargetReference: "main"}, {TagName: "v1.0.1", TargetReference: "main"}},
	})
	require.NoError(t, err)
	require.Len(t, results, 2)
	require.True(t, results[0].Published)
	require.True(t, results[1].Published)
	remote := inspectedRetagRemote(t, executor.commands)
	require.Contains(t, executor.commands, []string{"push", "--no-follow-tags", "--force-with-lease=refs/tags/v1.0.0:" + localOID, remote, localOID + ":refs/tags/v1.0.0"})
	require.Contains(t, executor.commands, []string{"push", "--no-follow-tags", "--force-with-lease=refs/tags/v1.0.1:", remote, localOID + ":refs/tags/v1.0.1"})
}

func inspectedRetagRemote(t *testing.T, commands [][]string) string {
	t.Helper()
	for _, command := range commands {
		if command[0] == "ls-remote" {
			require.Len(t, command, 3)
			require.True(t, strings.HasPrefix(command[2], "gix-retag-"))
			return command[2]
		}
	}
	t.Fatal("Retag did not inspect remote tags")
	return ""
}

func TestRetagPreservesLiteralUnicodeTagIdentity(t *testing.T) {
	const literalTag = "v1\u00a0"
	localOID := strings.Repeat("1", 40)
	otherOID := strings.Repeat("2", 40)
	executor := &retagContractExecutor{remoteTags: otherOID + "\trefs/tags/v1\n" + localOID + "\trefs/tags/" + literalTag + "\n"}
	service, err := NewService(ServiceDependencies{GitExecutor: executor})
	require.NoError(t, err)
	results, err := service.Retag(t.Context(), RetagOptions{
		RepositoryPath: t.TempDir(), Mappings: []RetagMapping{{TagName: literalTag, TargetReference: "main\u00a0"}},
	})
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, literalTag, results[0].TagName)
	require.Equal(t, "main\u00a0", results[0].TargetReference)
	ref := "refs/tags/" + literalTag
	require.Contains(t, executor.commands, []string{"push", "--no-follow-tags", "--force-with-lease=" + ref + ":" + localOID, inspectedRetagRemote(t, executor.commands), localOID + ":" + ref})
}

func TestRetagRejectsUnverifiedPublicationEndpointsBeforeMutation(t *testing.T) {
	const fetch = "https://example.test/repository.git\n"
	const other = "https://example.test/other.git\n"
	for _, scenario := range []struct {
		name, fetchURLs, pushURLs, expectedError string
	}{
		{name: "different push endpoint", fetchURLs: fetch, pushURLs: other, expectedError: "different fetch and push endpoints"},
		{name: "multiple push endpoints", fetchURLs: fetch, pushURLs: fetch + other, expectedError: "exactly one fetch and one push endpoint"},
		{name: "multiple fetch endpoints", fetchURLs: fetch + other, pushURLs: fetch, expectedError: "exactly one fetch and one push endpoint"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			executor := &retagContractExecutor{fetchURLs: scenario.fetchURLs, pushURLs: scenario.pushURLs}
			service, err := NewService(ServiceDependencies{GitExecutor: executor})
			require.NoError(t, err)
			results, err := service.Retag(t.Context(), RetagOptions{
				RepositoryPath: t.TempDir(), Mappings: []RetagMapping{{TagName: "v1", TargetReference: "main"}},
			})
			require.ErrorContains(t, err, scenario.expectedError)
			require.Empty(t, results)
			for _, command := range executor.commands {
				require.NotContains(t, []string{"ls-remote", "mktag", "update-ref", "push"}, command[0])
			}
		})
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
