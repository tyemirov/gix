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
