package workflow

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tyemirov/gix/internal/execshell"
)

type retagActionExecutor struct {
	commands []execshell.CommandDetails
}

func (executor *retagActionExecutor) ExecuteGit(_ context.Context, details execshell.CommandDetails) (execshell.ExecutionResult, error) {
	executor.commands = append(executor.commands, details)
	switch details.Arguments[0] {
	case "config":
		return execshell.ExecutionResult{StandardOutput: "false\n"}, nil
	case "rev-parse", "show-ref":
		return execshell.ExecutionResult{StandardOutput: strings.Repeat("1", 40) + "\n"}, nil
	case "symbolic-ref":
		return execshell.ExecutionResult{}, execshell.CommandFailedError{Result: execshell.ExecutionResult{ExitCode: 1}}
	case "--no-pager":
		if len(details.Arguments) >= 3 && details.Arguments[1] == "remote" && details.Arguments[2] == "get-url" {
			return execshell.ExecutionResult{StandardOutput: "https://github.com/example/repository.git\n"}, nil
		}
	case "mktag":
		return execshell.ExecutionResult{StandardOutput: strings.Repeat("2", 40) + "\n"}, nil
	case "var":
		return execshell.ExecutionResult{StandardOutput: "Test <test@example.com> 1234567890 +0000\n"}, nil
	}

	return execshell.ExecutionResult{}, nil
}

func (executor *retagActionExecutor) ExecuteGitHubCLI(context.Context, execshell.CommandDetails) (execshell.ExecutionResult, error) {
	return execshell.ExecutionResult{}, nil
}

func TestHandleReleaseRetagRequiresMappings(t *testing.T) {
	environment := &Environment{}
	repository := &RepositoryState{Path: "/tmp/repo"}

	err := handleReleaseRetagAction(context.Background(), environment, repository, map[string]any{})
	require.Error(t, err)
}

func TestHandleReleaseRetagExecutesService(t *testing.T) {
	executor := &retagActionExecutor{}
	buffer := &bytes.Buffer{}
	environment := &Environment{
		GitExecutor: executor,
		Output:      buffer,
	}
	repository := &RepositoryState{Path: "/tmp/repo"}
	parameters := map[string]any{
		"remote": "origin",
		"mappings": []any{
			map[string]any{"tag": "v1.0.0", "target": "main", "message": "Retag v1.0.0"},
		},
	}

	require.NoError(t, handleReleaseRetagAction(context.Background(), environment, repository, parameters))
	require.Contains(t, buffer.String(), "RETAGGED")
	require.True(t, len(executor.commands) >= 4)
}

func TestHandleReleaseRetagPreservesLiteralMappingReferences(t *testing.T) {
	const tag = "v1.0.0\u00a0"
	const target = "release\u00a0"
	for _, scenario := range []struct {
		name       string
		parameters map[string]any
	}{
		{name: "workflow map", parameters: map[string]any{
			"mappings": []any{map[string]any{"tag": tag, "target": target}},
		}},
		{name: "typed options", parameters: ReleaseRetagActionOptions{
			Mappings: []ReleaseRetagMappingOptions{{TagName: tag, TargetReference: target}},
		}.Options()},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			executor := &retagActionExecutor{}
			environment := &Environment{GitExecutor: executor}
			repository := &RepositoryState{Path: t.TempDir()}
			require.NoError(t, handleReleaseRetagAction(t.Context(), environment, repository, scenario.parameters))
			var commands [][]string
			for _, command := range executor.commands {
				commands = append(commands, command.Arguments)
			}
			require.Contains(t, commands, []string{"check-ref-format", "refs/tags/" + tag})
			require.Contains(t, commands, []string{"rev-parse", "--verify", "--end-of-options", target + "^{commit}"})
		})
	}
}
