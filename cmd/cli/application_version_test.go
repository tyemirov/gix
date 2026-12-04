package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

type stdoutCapture struct {
	original *os.File
	reader   *os.File
	writer   *os.File
}

func startStdoutCapture(t *testing.T) stdoutCapture {
	t.Helper()

	reader, writer, pipeError := os.Pipe()
	require.NoError(t, pipeError)

	capture := stdoutCapture{
		original: os.Stdout,
		reader:   reader,
		writer:   writer,
	}

	os.Stdout = writer
	return capture
}

func (capture *stdoutCapture) Stop(t *testing.T) string {
	t.Helper()

	os.Stdout = capture.original
	require.NoError(t, capture.writer.Close())

	capturedBytes, readError := io.ReadAll(capture.reader)
	require.NoError(t, readError)
	require.NoError(t, capture.reader.Close())

	output := string(capturedBytes)
	capture.reader = nil
	capture.writer = nil
	return output
}

func TestApplicationVersionFlagPrintsVersionAndExits(t *testing.T) {
	application := NewApplication()
	configureApplicationWithTestConfig(t, application)
	application.versionResolver = func(context.Context) string {
		return "v2.0.0"
	}

	exitCode := -1
	sentinel := "version-exit"
	application.exitFunction = func(code int) {
		exitCode = code
		panic(sentinel)
	}

	capture := startStdoutCapture(t)
	defer func() {
		if capture.reader != nil {
			_ = capture.Stop(t)
		}
	}()

	originalArgs := os.Args
	defer func() {
		os.Args = originalArgs
	}()
	os.Args = []string{"gix", "--version"}

	require.PanicsWithValue(t, sentinel, func() {
		_ = application.Execute()
	})

	output := capture.Stop(t)
	require.Equal(t, "gix version: v2.0.0\n", output)
	require.Equal(t, 0, exitCode)
}

func TestApplicationVersionCommandPrintsVersion(t *testing.T) {
	application := NewApplication()
	configureApplicationWithTestConfig(t, application)
	application.versionResolver = func(context.Context) string {
		return "v2.0.0"
	}

	exitCode := -1
	application.exitFunction = func(code int) {
		exitCode = code
		panic("unexpected exit invocation")
	}

	capture := startStdoutCapture(t)
	defer func() {
		if capture.reader != nil {
			_ = capture.Stop(t)
		}
	}()

	originalArgs := os.Args
	defer func() {
		os.Args = originalArgs
	}()
	os.Args = []string{"gix", "version"}

	require.NoError(t, application.Execute())

	output := capture.Stop(t)
	require.Equal(t, "gix version: v2.0.0\n", output)
	require.Equal(t, -1, exitCode)
}

func TestApplicationVersionBypassesConfigAndCommandExecution(t *testing.T) {
	testCases := []struct {
		name      string
		arguments []string
	}{
		{name: "standalone command", arguments: []string{"version"}},
		{name: "bare flag", arguments: []string{"--version"}},
		{name: "flag before command", arguments: []string{"--version", "audit"}},
		{name: "flag after command", arguments: []string{"audit", "--version", "yes"}},
		{name: "namespace", arguments: []string{"message", "--version=yes"}},
		{name: "web command", arguments: []string{"web", "--version"}},
		{name: "required operands", arguments: []string{"discard", "--version"}},
		{name: "initialization", arguments: []string{"init", "--version"}},
		{name: "built-in completion", arguments: []string{"completion", "bash", "--version"}},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			application := NewApplication()
			application.versionResolver = func(context.Context) string { return "v2.0.0" }
			initCommand, _, err := application.rootCommand.Find([]string{"init"})
			require.NoError(t, err)
			initCommand.RunE = func(*cobra.Command, []string) error {
				t.Fatal("version request ran configuration initialization")
				return nil
			}
			var output bytes.Buffer
			require.NoError(t, application.ExecuteWithOptions(ExecutionOptions{
				Arguments:      append([]string{"--config", filepath.Join(t.TempDir(), "missing.yml")}, testCase.arguments...),
				StandardOutput: &output,
			}))
			require.Equal(t, "gix version: v2.0.0\n", output.String())
		})
	}
}

func TestApplicationVersionPreservesHelpAndExplicitFalse(t *testing.T) {
	application := NewApplication()
	application.versionResolver = func(context.Context) string {
		t.Fatal("help request resolved the version")
		return ""
	}
	var output bytes.Buffer
	require.NoError(t, application.ExecuteWithOptions(ExecutionOptions{
		Arguments:      []string{"discard", "--version", "--help"},
		StandardOutput: &output,
	}))
	require.Contains(t, output.String(), "gix discard <path>")

	application = NewApplication()
	require.ErrorContains(t, application.ExecuteWithOptions(ExecutionOptions{
		Arguments: []string{"audit", "--version=no", "--config", filepath.Join(t.TempDir(), "missing.yml")},
	}), "missing.yml")
}

func TestApplicationPreservesLiteralFlagOperands(t *testing.T) {
	for _, paths := range [][]string{{"--version"}, {"--web", "README.md"}} {
		t.Run(paths[0], func(t *testing.T) {
			application := NewApplication()
			application.versionResolver = func(context.Context) string {
				t.Fatal("literal operand resolved the CLI version")
				return ""
			}
			command, _, err := application.rootCommand.Find([]string{"discard"})
			require.NoError(t, err)
			var operands []string
			command.RunE = func(_ *cobra.Command, arguments []string) error {
				operands = arguments
				return nil
			}
			require.NoError(t, application.ExecuteWithOptions(ExecutionOptions{
				Arguments: append([]string{"discard", "--"}, paths...),
			}))
			require.Equal(t, paths, operands)
		})
	}
}

func TestApplicationChangelogVersionIsReleaseLabel(t *testing.T) {
	for _, label := range []string{"v2.0.0", "yes"} {
		t.Run(label, func(t *testing.T) {
			application := NewApplication()
			configureApplicationWithTestConfig(t, application)
			application.versionResolver = func(context.Context) string {
				t.Fatal("changelog label resolved the CLI version")
				return ""
			}
			command, _, err := application.rootCommand.Find([]string{"message", "changelog"})
			require.NoError(t, err)
			var releaseLabel string
			command.RunE = func(cmd *cobra.Command, _ []string) error {
				var readErr error
				releaseLabel, readErr = cmd.Flags().GetString("version")
				return readErr
			}
			require.NoError(t, application.ExecuteWithOptions(ExecutionOptions{
				Arguments: []string{"message", "changelog", "--version", label},
			}))
			require.Equal(t, label, releaseLabel)
		})
	}
}
