package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	flagutils "github.com/tyemirov/gix/internal/utils/flags"
)

// ExecutionOptions describes a single in-process CLI execution.
type ExecutionOptions struct {
	Arguments      []string
	Context        context.Context
	StandardInput  io.Reader
	StandardOutput io.Writer
	StandardError  io.Writer
	ExitOnVersion  bool
	// WebListenerReady runs after the web command binds its listener.
	WebListenerReady func()
}

type versionInvocation struct {
	context.Context
	application *Application
	requested   bool
}

// VersionOutput resolves the version when Cobra renders the global version flag.
func (invocation *versionInvocation) VersionOutput() string {
	invocation.requested = true
	return invocation.application.versionOutput(invocation.Context)
}

func enableApplicationVersion(command *cobra.Command, versionFlag *pflag.Flag) {
	// A command can define its own flag with this name, such as the changelog label.
	if command.Flag(versionFlag.Name) == versionFlag {
		command.Version = applicationNameConstant
	}
	for _, child := range command.Commands() {
		enableApplicationVersion(child, versionFlag)
	}
}

// ExecuteWithOptions runs the configured Cobra command hierarchy with explicit arguments and I/O streams.
func (application *Application) ExecuteWithOptions(options ExecutionOptions) error {
	executionContext := options.Context
	if executionContext == nil {
		executionContext = context.Background()
	}

	normalizedArguments := flagutils.NormalizeToggleArguments(options.Arguments)

	invocation := &versionInvocation{Context: executionContext, application: application}
	application.webListenerReady = options.WebListenerReady
	application.rootCommand.SetContext(invocation)
	application.rootCommand.SetArgs(normalizedArguments)
	if options.StandardInput != nil {
		application.rootCommand.SetIn(options.StandardInput)
	}
	if options.StandardOutput != nil {
		application.rootCommand.SetOut(options.StandardOutput)
	}
	if options.StandardError != nil {
		application.rootCommand.SetErr(options.StandardError)
	}
	application.rootCommand.InitDefaultHelpCmd()
	application.rootCommand.InitDefaultCompletionCmd(normalizedArguments...)
	enableApplicationVersion(application.rootCommand, application.rootCommand.PersistentFlags().Lookup(versionFlagNameConstant))

	executionError := application.rootCommand.Execute()
	if syncError := application.flushLogger(); syncError != nil {
		return fmt.Errorf(loggerSyncErrorTemplateConstant, syncError)
	}
	if executionError == nil && invocation.requested && options.ExitOnVersion {
		application.exitFunction(0)
	}
	return executionError
}
