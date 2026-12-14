package syncflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/utils"
	flagutils "github.com/tyemirov/gix/internal/utils/flags"
	"github.com/tyemirov/gix/internal/workflow"
)

func TestCommandBuilds(t *testing.T) {
	builder := CommandBuilder{}
	command, err := builder.Build()
	require.NoError(t, err)
	require.IsType(t, &cobra.Command{}, command)
}

func TestCommandUsageIncludesRemoteOrBranchPlaceholder(t *testing.T) {
	builder := CommandBuilder{}
	command, err := builder.Build()
	require.NoError(t, err)
	require.Contains(t, command.Use, "[remote-url|branch]")
}

func TestCommandAllowsMissingBranchAndUsesConfiguredFallback(t *testing.T) {
	builder := CommandBuilder{
		LoggerProvider: func() *zap.Logger { return zap.NewNop() },
		ConfigurationProvider: func() CommandConfiguration {
			return CommandConfiguration{DefaultBranch: "main", RepositoryRoots: []string{t.TempDir()}, RemoteName: "origin"}
		},
		GitExecutor: &stubGitExecutor{},
	}
	runner := &recordingTaskRunner{}
	builder.TaskRunnerFactory = func(deps workflow.Dependencies) TaskRunnerExecutor {
		runner.dependencies = deps
		return runner
	}
	command, err := builder.Build()
	require.NoError(t, err)
	flagutils.BindRootFlags(command, flagutils.RootFlagValues{}, flagutils.RootFlagDefinition{Enabled: true})

	contextAccessor := utils.NewCommandContextAccessor()
	command.SetContext(contextAccessor.WithExecutionFlags(context.Background(), utils.ExecutionFlags{}))

	require.NoError(t, command.RunE(command, []string{}))
	require.Len(t, runner.definitions, 1)
	require.Equal(t, "Sync main", runner.definitions[0].Name)
	require.Len(t, runner.definitions[0].Actions, 1)
	action := runner.definitions[0].Actions[0]
	_, explicitExists := action.Options[taskOptionBranchName]
	require.False(t, explicitExists)
	require.Equal(t, "main", action.Options[taskOptionConfiguredDefaultBranch])
}

func TestCommandExecutesAcrossRoots(t *testing.T) {
	temporaryRoot := t.TempDir()
	executor := &stubGitExecutor{}
	runner := &recordingTaskRunner{}
	builder := CommandBuilder{
		LoggerProvider: func() *zap.Logger { return zap.NewNop() },
		ConfigurationProvider: func() CommandConfiguration {
			return CommandConfiguration{RepositoryRoots: []string{temporaryRoot}, RemoteName: "origin"}
		},
		GitExecutor: executor,
		TaskRunnerFactory: func(deps workflow.Dependencies) TaskRunnerExecutor {
			runner.dependencies = deps
			return runner
		},
	}
	command, err := builder.Build()
	require.NoError(t, err)
	flagutils.BindRootFlags(command, flagutils.RootFlagValues{}, flagutils.RootFlagDefinition{Enabled: true})

	contextAccessor := utils.NewCommandContextAccessor()
	command.SetContext(contextAccessor.WithExecutionFlags(context.Background(), utils.ExecutionFlags{}))

	require.NoError(t, command.RunE(command, []string{"feature/foo"}))
	require.Equal(t, []string{temporaryRoot}, runner.roots)
	require.Len(t, runner.definitions, 1)
	require.Len(t, runner.definitions[0].Actions, 1)
	action := runner.definitions[0].Actions[0]
	require.Equal(t, taskTypeBranchSync, action.Type)
	require.Equal(t, "feature/foo", action.Options[taskOptionBranchName])
	require.Equal(t, "origin", action.Options[taskOptionBranchRemote])
	require.NotContains(t, action.Options, taskOptionObsoletePullRequestMode)
	require.NotContains(t, action.Options, "base_branch")
}

func TestCommandSuppressesWorkflowFailureEcho(t *testing.T) {
	testCases := []struct {
		name       string
		runError   error
		branchName string
	}{
		{
			name:       "missing_pull_request",
			runError:   errors.New(`branch "feature/foo" does not have an open pull request`),
			branchName: "feature/foo",
		},
		{
			name:       "local_branch_ahead_of_remote",
			runError:   errors.New(`local branch "bugfix/B025-auth-console-coop-header" has commits not on origin/bugfix/B025-auth-console-coop-header`),
			branchName: "bugfix/B025-auth-console-coop-header",
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			temporaryRoot := t.TempDir()
			runner := &recordingTaskRunner{
				errorOutput: testCase.runError.Error(),
				err:         testCase.runError,
			}
			builder := CommandBuilder{
				LoggerProvider: func() *zap.Logger { return zap.NewNop() },
				ConfigurationProvider: func() CommandConfiguration {
					return CommandConfiguration{RepositoryRoots: []string{temporaryRoot}, RemoteName: "origin"}
				},
				GitExecutor: &stubGitExecutor{},
				TaskRunnerFactory: func(deps workflow.Dependencies) TaskRunnerExecutor {
					runner.dependencies = deps
					return runner
				},
			}
			command, err := builder.Build()
			require.NoError(t, err)
			errorOutput := &strings.Builder{}
			command.SetErr(errorOutput)
			flagutils.BindRootFlags(command, flagutils.RootFlagValues{}, flagutils.RootFlagDefinition{Enabled: true})

			contextAccessor := utils.NewCommandContextAccessor()
			command.SetContext(contextAccessor.WithExecutionFlags(context.Background(), utils.ExecutionFlags{}))

			require.ErrorIs(t, command.RunE(command, []string{testCase.branchName}), testCase.runError)
			require.Equal(t, "", errorOutput.String())
		})
	}
}

func TestCommandKeepsWorkflowStandardOutput(t *testing.T) {
	temporaryRoot := t.TempDir()
	runner := &recordingTaskRunner{
		standardOutput: "SYNCED: /tmp/project (feature/foo)\n",
	}
	builder := CommandBuilder{
		LoggerProvider: func() *zap.Logger { return zap.NewNop() },
		ConfigurationProvider: func() CommandConfiguration {
			return CommandConfiguration{RepositoryRoots: []string{temporaryRoot}, RemoteName: "origin"}
		},
		GitExecutor: &stubGitExecutor{},
		TaskRunnerFactory: func(deps workflow.Dependencies) TaskRunnerExecutor {
			runner.dependencies = deps
			return runner
		},
	}
	command, err := builder.Build()
	require.NoError(t, err)
	output := &strings.Builder{}
	command.SetOut(output)
	flagutils.BindRootFlags(command, flagutils.RootFlagValues{}, flagutils.RootFlagDefinition{Enabled: true})

	contextAccessor := utils.NewCommandContextAccessor()
	command.SetContext(contextAccessor.WithExecutionFlags(context.Background(), utils.ExecutionFlags{}))

	require.NoError(t, command.RunE(command, []string{"feature/foo"}))
	require.Equal(t, "SYNCED: /tmp/project (feature/foo)\n", output.String())
}

func TestCommandPropagatesPullRequestTitleAndBodyOptions(t *testing.T) {
	temporaryRoot := t.TempDir()
	runner := &recordingTaskRunner{}
	builder := CommandBuilder{
		LoggerProvider: func() *zap.Logger { return zap.NewNop() },
		ConfigurationProvider: func() CommandConfiguration {
			return CommandConfiguration{RepositoryRoots: []string{temporaryRoot}, RemoteName: "origin"}
		},
		GitExecutor: &stubGitExecutor{},
		TaskRunnerFactory: func(deps workflow.Dependencies) TaskRunnerExecutor {
			runner.dependencies = deps
			return runner
		},
	}
	command, err := builder.Build()
	require.NoError(t, err)
	flagutils.BindRootFlags(command, flagutils.RootFlagValues{}, flagutils.RootFlagDefinition{Enabled: true})

	require.NoError(t, command.Flags().Set(taskOptionPullRequestTitle, "docs: explain sync"))
	require.NoError(t, command.Flags().Set(taskOptionPullRequestBody, "Explain the reviewer-facing reason."))

	contextAccessor := utils.NewCommandContextAccessor()
	command.SetContext(contextAccessor.WithExecutionFlags(context.Background(), utils.ExecutionFlags{}))

	require.NoError(t, command.RunE(command, []string{"feature/foo"}))
	require.Len(t, runner.definitions, 1)
	action := runner.definitions[0].Actions[0]
	require.Equal(t, "docs: explain sync", action.Options[taskOptionPullRequestTitle])
	require.Equal(t, "Explain the reviewer-facing reason.", action.Options[taskOptionPullRequestBody])
}

func TestCommandPropagatesConfiguredPullRequestTitleAndBodyOptions(t *testing.T) {
	temporaryRoot := t.TempDir()
	runner := &recordingTaskRunner{}
	builder := CommandBuilder{
		LoggerProvider: func() *zap.Logger { return zap.NewNop() },
		ConfigurationProvider: func() CommandConfiguration {
			return CommandConfiguration{
				RepositoryRoots: []string{temporaryRoot},
				RemoteName:      "origin",
				PullRequest: PullRequestConfiguration{
					Title: "docs: explain configured sync",
					Body:  "Explain the configured reviewer-facing reason.",
				},
			}
		},
		GitExecutor: &stubGitExecutor{},
		TaskRunnerFactory: func(deps workflow.Dependencies) TaskRunnerExecutor {
			runner.dependencies = deps
			return runner
		},
	}
	command, err := builder.Build()
	require.NoError(t, err)
	flagutils.BindRootFlags(command, flagutils.RootFlagValues{}, flagutils.RootFlagDefinition{Enabled: true})

	contextAccessor := utils.NewCommandContextAccessor()
	command.SetContext(contextAccessor.WithExecutionFlags(context.Background(), utils.ExecutionFlags{}))

	require.NoError(t, command.RunE(command, []string{"feature/foo"}))
	require.Len(t, runner.definitions, 1)
	action := runner.definitions[0].Actions[0]
	require.Equal(t, "docs: explain configured sync", action.Options[taskOptionPullRequestTitle])
	require.Equal(t, "Explain the configured reviewer-facing reason.", action.Options[taskOptionPullRequestBody])
}

func TestCommandStashFlagSelectsStashStrategy(t *testing.T) {
	temporaryRoot := t.TempDir()
	executor := &stubGitExecutor{}
	runner := &recordingTaskRunner{}
	builder := CommandBuilder{
		LoggerProvider: func() *zap.Logger { return zap.NewNop() },
		ConfigurationProvider: func() CommandConfiguration {
			return CommandConfiguration{RepositoryRoots: []string{temporaryRoot}, RemoteName: "origin"}
		},
		GitExecutor: executor,
		TaskRunnerFactory: func(deps workflow.Dependencies) TaskRunnerExecutor {
			runner.dependencies = deps
			return runner
		},
	}
	command, err := builder.Build()
	require.NoError(t, err)
	flagutils.BindRootFlags(command, flagutils.RootFlagValues{}, flagutils.RootFlagDefinition{Enabled: true})

	require.NoError(t, command.Flags().Set(stashFlagNameConstant, "true"))
	require.NoError(t, command.Flags().Set(requireCleanFlagNameConstant, "false"))

	contextAccessor := utils.NewCommandContextAccessor()
	command.SetContext(contextAccessor.WithExecutionFlags(context.Background(), utils.ExecutionFlags{}))

	require.NoError(t, command.RunE(command, []string{"feature/foo"}))
	require.Len(t, runner.definitions, 1)
	action := runner.definitions[0].Actions[0]
	require.Equal(t, taskTypeBranchSync, action.Type)
	require.NotContains(t, action.Options, taskOptionRefreshEnabled)
	require.Equal(t, true, action.Options[taskOptionStashChanges])
	require.Equal(t, false, action.Options[taskOptionRequireClean])
	require.NotContains(t, action.Options, taskOptionObsoletePullRequestMode)
}

func TestCommandPropagatesRequireCleanFalseWithoutRecoveryFlag(t *testing.T) {
	temporaryRoot := t.TempDir()
	runner := &recordingTaskRunner{}
	builder := CommandBuilder{
		LoggerProvider: func() *zap.Logger { return zap.NewNop() },
		ConfigurationProvider: func() CommandConfiguration {
			return CommandConfiguration{RepositoryRoots: []string{temporaryRoot}, RemoteName: "origin"}
		},
		GitExecutor: &stubGitExecutor{},
		TaskRunnerFactory: func(deps workflow.Dependencies) TaskRunnerExecutor {
			runner.dependencies = deps
			return runner
		},
	}
	command, err := builder.Build()
	require.NoError(t, err)
	flagutils.BindRootFlags(command, flagutils.RootFlagValues{}, flagutils.RootFlagDefinition{Enabled: true})
	require.NoError(t, command.Flags().Set(requireCleanFlagNameConstant, "false"))

	contextAccessor := utils.NewCommandContextAccessor()
	command.SetContext(contextAccessor.WithExecutionFlags(context.Background(), utils.ExecutionFlags{}))

	require.NoError(t, command.RunE(command, []string{"feature/foo"}))
	require.Len(t, runner.definitions, 1)
	action := runner.definitions[0].Actions[0]
	require.Equal(t, false, action.Options[taskOptionRequireClean])
	_, refreshExists := action.Options[taskOptionRefreshEnabled]
	require.False(t, refreshExists)
}

func TestCommandRemoteTargetClonesIntoEmptyDirectory(t *testing.T) {
	originalWorkingDirectory, workingDirectoryError := os.Getwd()
	require.NoError(t, workingDirectoryError)
	temporaryDirectory := t.TempDir()
	require.NoError(t, os.Chdir(temporaryDirectory))
	t.Cleanup(func() {
		require.NoError(t, os.Chdir(originalWorkingDirectory))
	})

	executor := &stubGitExecutor{responses: []stubGitResponse{{err: errors.New("not a git repository")}}}
	builder := CommandBuilder{
		LoggerProvider: func() *zap.Logger { return zap.NewNop() },
		ConfigurationProvider: func() CommandConfiguration {
			return CommandConfiguration{RepositoryRoots: []string{temporaryDirectory}, RemoteName: "origin"}
		},
		GitExecutor: executor,
	}
	command, err := builder.Build()
	require.NoError(t, err)
	output := &strings.Builder{}
	command.SetOut(output)
	flagutils.BindRootFlags(command, flagutils.RootFlagValues{}, flagutils.RootFlagDefinition{Enabled: true})

	contextAccessor := utils.NewCommandContextAccessor()
	command.SetContext(contextAccessor.WithExecutionFlags(context.Background(), utils.ExecutionFlags{}))

	require.NoError(t, command.RunE(command, []string{"https://github.com/owner/project.git"}))
	require.Len(t, executor.recorded, 2)
	require.Equal(t, []string{"rev-parse", "--show-toplevel"}, executor.recorded[0].Arguments)
	require.Equal(t, []string{"clone", "https://github.com/owner/project.git", "."}, executor.recorded[1].Arguments)
	require.Equal(t, "CLONED: https://github.com/owner/project\n", output.String())
}

func TestCommandRemoteTargetShowsRepositoryLinkWhenAttached(t *testing.T) {
	const remote = "git@github.com:owner/project.git"
	executor := &stubGitExecutor{responses: []stubGitResponse{
		{result: execshell.ExecutionResult{StandardOutput: "/workspace/project\n"}},
		{result: execshell.ExecutionResult{StandardOutput: remote + "\n"}},
	}}
	command := &cobra.Command{}
	command.SetContext(context.Background())
	output := &strings.Builder{}
	command.SetOut(output)
	require.NoError(t, syncRemoteTarget(command, executor, "https://github.com/OWNER/project"))
	require.Equal(t, "ATTACHED: https://github.com/owner/project\n", output.String())
}

func TestSyncRepositoryURL(t *testing.T) {
	for _, test := range []struct{ remote, want string }{
		{"ssh://git@github.com:22/owner/project.git", "https://github.com/owner/project"},
		{"git@[::1]:team/project.git", "https://[::1]/team/project"},
		{"[2001:db8::1]:/team/project.git", "https://[2001:db8::1]/team/project"},
		{"git@[fe80::1%en0]:team/project.git", "https://[fe80::1%25en0]/team/project"},
		{"git@host:team/issue#20?100%Project.git", "https://host/team/issue%2320%3F100%25Project"},
		{"git@host:team/one%20two.git", "https://host/team/one%2520two"},
		{"https://user@example.com:8443/team/project.git/?query=1#section", "https://example.com:8443/team/project"},
		{"../local repo.git", "file:///workspace/local%20repo.git"},
		{"file:///workspace/project.git", "file:///workspace/project.git"},
		{"file:///tmp/issue#20.git", "file:///tmp/issue%2320.git"},
		{"file:///tmp/100%Project.git", "file:///tmp/100%25Project.git"},
		{"file://server/share/A%20B?100%Project.git", "file://server/share/A%20B%3F100%25Project.git"},
	} {
		t.Run(test.remote, func(t *testing.T) {
			link, err := syncRepositoryURL(test.remote, "/workspace/project")
			require.NoError(t, err)
			require.Equal(t, test.want, link)
		})
	}
}

func TestSyncLocalRepositoryURL(t *testing.T) {
	for _, test := range []struct{ path, want string }{
		{"C:/repos/project.git", "file:///C:/repos/project.git"},
		{"//server/share/local repo.git", "file://server/share/local%20repo.git"},
	} {
		t.Run(test.path, func(t *testing.T) {
			require.Equal(t, test.want, syncLocalRepositoryURL(test.path))
		})
	}
}

func TestCommandRejectsConflictingRecoveryFlags(t *testing.T) {
	builder := CommandBuilder{
		LoggerProvider: func() *zap.Logger { return zap.NewNop() },
		ConfigurationProvider: func() CommandConfiguration {
			return CommandConfiguration{RepositoryRoots: []string{t.TempDir()}, RemoteName: "origin"}
		},
		GitExecutor: &stubGitExecutor{},
	}
	command, err := builder.Build()
	require.NoError(t, err)
	flagutils.BindRootFlags(command, flagutils.RootFlagValues{}, flagutils.RootFlagDefinition{Enabled: true})

	require.NoError(t, command.Flags().Set(stashFlagNameConstant, "true"))
	require.NoError(t, command.Flags().Set(commitFlagNameConstant, "true"))

	contextAccessor := utils.NewCommandContextAccessor()
	command.SetContext(contextAccessor.WithExecutionFlags(context.Background(), utils.ExecutionFlags{}))

	require.Error(t, command.RunE(command, []string{"feature/foo"}))
}

type recordingTaskRunner struct {
	dependencies   workflow.Dependencies
	roots          []string
	definitions    []workflow.TaskDefinition
	runtimeOptions workflow.RuntimeOptions
	standardOutput string
	errorOutput    string
	err            error
}

func (runner *recordingTaskRunner) Run(ctx context.Context, roots []string, definitions []workflow.TaskDefinition, options workflow.RuntimeOptions) (workflow.ExecutionOutcome, error) {
	runner.roots = append([]string{}, roots...)
	runner.definitions = append([]workflow.TaskDefinition{}, definitions...)
	runner.runtimeOptions = options
	if strings.TrimSpace(runner.standardOutput) != "" && runner.dependencies.Output != nil {
		fmt.Fprint(runner.dependencies.Output, runner.standardOutput)
	}
	if strings.TrimSpace(runner.errorOutput) != "" && runner.dependencies.Errors != nil && !runner.dependencies.SuppressOperationFailureOutput {
		fmt.Fprintln(runner.dependencies.Errors, runner.errorOutput)
	}
	return workflow.ExecutionOutcome{}, runner.err
}
