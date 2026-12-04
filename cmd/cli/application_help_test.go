package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func readApplicationHelp(t *testing.T, arguments ...string) string {
	t.Helper()

	var output bytes.Buffer
	application := NewApplication()
	require.NoError(t, application.ExecuteWithOptions(ExecutionOptions{
		Arguments:      append([]string{"--config", filepath.Join(t.TempDir(), "missing.yml")}, arguments...),
		StandardOutput: &output,
	}))
	return output.String()
}

func TestApplicationHelpDescribesPublicEntryPoints(t *testing.T) {
	help := readApplicationHelp(t, "--help")

	for _, line := range []string{
		"gix [command]",
		"gix web --roots ~/Development",
		"Start the local repository workspace",
		"/etc/gix/config.yml",
		"$HOME/.gix/config.yml",
		"Inspect repositories and generate audit reports",
		"open pull requests when needed",
		"delete the previous branch",
		"gix workflow --list-presets",
	} {
		require.Contains(t, help, line)
	}
	require.NotContains(t, help, "<yes|NO>")
	require.NotContains(t, help, "Audit and reconcile")
}

func TestApplicationHelpDiscoveryWorksWithoutConfiguration(t *testing.T) {
	require.Equal(t, readApplicationHelp(t, "--help"), readApplicationHelp(t))
	require.Equal(t, readApplicationHelp(t, "--help"), readApplicationHelp(t, "help"))
	require.Equal(t, readApplicationHelp(t, "workflow", "--help"), readApplicationHelp(t, "help", "workflow"))
	require.Equal(t, readApplicationHelp(t, "message", "--help"), readApplicationHelp(t, "message"))
}

func TestApplicationHelpDescribesWorkflowModes(t *testing.T) {
	help := readApplicationHelp(t, "workflow", "--help")

	require.Contains(t, help, "gix workflow [file|preset] [flags]")
	require.Contains(t, help, "workflow defined in config.yml")
	require.Contains(t, help, "gix workflow --list-presets")
	require.NotContains(t, help, "gix web")
	require.NotContains(t, help, "(default 1) (default 1)")
}

func TestApplicationHelpResolvesMessageAliases(t *testing.T) {
	require.Equal(t, readApplicationHelp(t, "message", "commit", "--help"), readApplicationHelp(t, "message", "msg", "--help"))
	require.Equal(t, readApplicationHelp(t, "message", "changelog", "--help"), readApplicationHelp(t, "message", "section", "--help"))
}

func TestApplicationHelpDescribesDiscardScope(t *testing.T) {
	help := readApplicationHelp(t, "discard", "--help")
	require.Contains(t, help, "Repository scope is the current checkout.")
	require.Contains(t, help, "--roots and --remote apply to other commands.")
}

func TestApplicationWebHelpListsCommandOptions(t *testing.T) {
	help := readApplicationHelp(t, "web", "--help")
	for _, expected := range []string{"gix web [flags]", "--bind HOST", "--port PORT", "--roots DIR", "127.0.0.1", "8080"} {
		require.Contains(t, help, expected)
	}
}

func TestApplicationWebFlagsAreCommandScoped(t *testing.T) {
	for _, flag := range []string{"--web", "--bind=localhost", "--port=8090"} {
		t.Run(flag, func(t *testing.T) {
			flagName, _, _ := strings.Cut(flag, "=")
			var output bytes.Buffer
			application := NewApplication()
			application.configurationFilePath = filepath.Join(t.TempDir(), "missing.yml")
			require.ErrorContains(t, application.ExecuteWithOptions(ExecutionOptions{
				Arguments:      []string{flag},
				StandardOutput: &output,
			}), "unknown flag: "+flagName)
			require.Empty(t, output.String())
			require.NotContains(t, readApplicationHelp(t, "version", "--help"), flagName)
			require.NotContains(t, readApplicationHelp(t, "--help"), flagName)
		})
	}
}
