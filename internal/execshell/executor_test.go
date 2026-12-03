package execshell_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/githubauth"
)

const (
	testExecutionSuccessCaseNameConstant              = "success"
	testExecutionFailureCaseNameConstant              = "failure_exit_code"
	testExecutionRunnerErrorCaseNameConstant          = "runner_error"
	testGitWrapperCaseNameConstant                    = "git_wrapper"
	testGitHubWrapperCaseNameConstant                 = "github_wrapper"
	testCurlWrapperCaseNameConstant                   = "curl_wrapper"
	testCommandArgumentConstant                       = "--version"
	testWorkingDirectoryConstant                      = "."
	testStandardErrorOutputConstant                   = "failure"
	testRunnerFailureMessageConstant                  = "runner failure"
	testLoggerInitializationCaseNameConstant          = "logger_validation"
	testRunnerInitializationCaseNameConstant          = "runner_validation"
	testSuccessfulInitializationCaseNameConstant      = "successful_initialization"
	testGitHubRepoViewPrimaryArgumentConstant         = "repo"
	testGitHubRepoViewSubcommandConstant              = "view"
	testGitHubRepositoryArgumentConstant              = "owner/repo"
	testGitHubRepoViewSuccessMessageConstant          = "Retrieved repository details for owner/repo"
	testGitHubRepoViewFailureMessageConstant          = "Failed to retrieve repository details for owner/repo (exit code 1: failure)"
	testGitHubRepoViewExecutionFailureMessageConstant = "Unable to retrieve repository details for owner/repo: runner failure"
	testGitRunnerErrorMessageConstant                 = "git --version (in .) failed: runner failure"
)

type recordingCommandRunner struct {
	executionResult  execshell.ExecutionResult
	executionError   error
	beforeReturn     func()
	recordedCommands []execshell.ShellCommand
}

func (runner *recordingCommandRunner) Run(executionContext context.Context, command execshell.ShellCommand) (execshell.ExecutionResult, error) {
	runner.recordedCommands = append(runner.recordedCommands, command)
	if runner.beforeReturn != nil {
		runner.beforeReturn()
	}
	return runner.executionResult, runner.executionError
}

func TestShellExecutorInitializationValidation(testInstance *testing.T) {
	testCases := []struct {
		name          string
		logger        *zap.Logger
		runner        execshell.CommandRunner
		expectError   error
		expectSuccess bool
	}{
		{
			name:        testLoggerInitializationCaseNameConstant,
			logger:      nil,
			runner:      &recordingCommandRunner{},
			expectError: execshell.ErrLoggerNotConfigured,
		},
		{
			name:        testRunnerInitializationCaseNameConstant,
			logger:      zap.NewNop(),
			runner:      nil,
			expectError: execshell.ErrCommandRunnerNotConfigured,
		},
		{
			name:          testSuccessfulInitializationCaseNameConstant,
			logger:        zap.NewNop(),
			runner:        &recordingCommandRunner{},
			expectSuccess: true,
		},
	}

	for _, testCase := range testCases {
		testInstance.Run(testCase.name, func(testInstance *testing.T) {
			executor, creationError := execshell.NewShellExecutor(testCase.logger, testCase.runner, false)
			if testCase.expectSuccess {
				require.NoError(testInstance, creationError)
				require.NotNil(testInstance, executor)
			} else {
				require.Error(testInstance, creationError)
				require.ErrorIs(testInstance, creationError, testCase.expectError)
			}
		})
	}
}

func TestShellExecutorExecuteBehavior(testInstance *testing.T) {
	testCases := []struct {
		name             string
		runnerResult     execshell.ExecutionResult
		runnerError      error
		expectErrorType  any
		expectedLogCount int
		expectedLevels   []zapcore.Level
	}{
		{
			name: testExecutionSuccessCaseNameConstant,
			runnerResult: execshell.ExecutionResult{
				StandardOutput: "ok",
				ExitCode:       0,
			},
			expectedLogCount: 2,
			expectedLevels:   []zapcore.Level{zap.InfoLevel, zap.InfoLevel},
		},
		{
			name: testExecutionFailureCaseNameConstant,
			runnerResult: execshell.ExecutionResult{
				StandardError: testStandardErrorOutputConstant,
				ExitCode:      1,
			},
			expectErrorType:  execshell.CommandFailedError{},
			expectedLogCount: 2,
			expectedLevels:   []zapcore.Level{zap.InfoLevel, zap.WarnLevel},
		},
		{
			name:             testExecutionRunnerErrorCaseNameConstant,
			runnerError:      errors.New(testRunnerFailureMessageConstant),
			expectErrorType:  execshell.CommandExecutionError{},
			expectedLogCount: 2,
			expectedLevels:   []zapcore.Level{zap.InfoLevel, zap.ErrorLevel},
		},
		{
			name:             "uncanceled_runner_context_error",
			runnerError:      context.Canceled,
			expectErrorType:  execshell.CommandExecutionError{},
			expectedLogCount: 2,
			expectedLevels:   []zapcore.Level{zap.InfoLevel, zap.ErrorLevel},
		},
	}

	for _, testCase := range testCases {
		testInstance.Run(testCase.name, func(testInstance *testing.T) {
			observerCore, observerLogs := observer.New(zap.DebugLevel)
			logger := zap.New(observerCore)

			recordingRunner := &recordingCommandRunner{
				executionResult: testCase.runnerResult,
				executionError:  testCase.runnerError,
			}

			shellExecutor, creationError := execshell.NewShellExecutor(logger, recordingRunner, false)
			require.NoError(testInstance, creationError)

			commandDetails := execshell.CommandDetails{Arguments: []string{testCommandArgumentConstant}, WorkingDirectory: testWorkingDirectoryConstant}
			executionResult, executionError := shellExecutor.ExecuteGit(context.Background(), commandDetails)

			if testCase.expectErrorType != nil {
				require.Error(testInstance, executionError)
				require.IsType(testInstance, testCase.expectErrorType, executionError)
				require.Empty(testInstance, executionResult.StandardOutput)
			} else {
				require.NoError(testInstance, executionError)
				require.Equal(testInstance, testCase.runnerResult.StandardOutput, executionResult.StandardOutput)
			}

			capturedLogs := observerLogs.All()
			require.Len(testInstance, capturedLogs, testCase.expectedLogCount)
			for logIndex := range capturedLogs {
				require.Equal(testInstance, testCase.expectedLevels[logIndex], capturedLogs[logIndex].Level)
			}
		})
	}
}

func TestShellExecutorDoesNotLogCallerCancellation(testInstance *testing.T) {
	testCases := []struct {
		name        string
		result      execshell.ExecutionResult
		runnerError error
	}{
		{name: "runner_error", runnerError: context.Canceled},
		{name: "signaled_result", result: execshell.ExecutionResult{ExitCode: -1}},
	}

	for _, testCase := range testCases {
		testInstance.Run(testCase.name, func(testInstance *testing.T) {
			observerCore, observerLogs := observer.New(zap.DebugLevel)
			logger := zap.New(observerCore)
			executionContext, cancelExecution := context.WithCancel(context.Background())

			recordingRunner := &recordingCommandRunner{
				executionResult: testCase.result,
				executionError:  testCase.runnerError,
				beforeReturn:    cancelExecution,
			}

			shellExecutor, creationError := execshell.NewShellExecutor(logger, recordingRunner, true)
			require.NoError(testInstance, creationError)

			_, executionError := shellExecutor.ExecuteGit(executionContext, execshell.CommandDetails{
				Arguments:        []string{"ls-remote", "--heads", "origin"},
				WorkingDirectory: testWorkingDirectoryConstant,
			})

			require.ErrorIs(testInstance, executionError, context.Canceled)
			require.Len(testInstance, observerLogs.All(), 1)
			require.Equal(testInstance, zap.InfoLevel, observerLogs.All()[0].Level)
		})
	}
}

func TestShellExecutorPreservesCompletedOutcomeWhenCancellationRacesReturn(testInstance *testing.T) {
	testCases := []struct {
		name             string
		result           execshell.ExecutionResult
		runnerError      error
		expectedLogLevel zapcore.Level
		assertOutcome    func(*testing.T, execshell.ExecutionResult, error)
	}{
		{
			name:             "success",
			result:           execshell.ExecutionResult{StandardOutput: "ok"},
			expectedLogLevel: zap.InfoLevel,
			assertOutcome: func(testInstance *testing.T, result execshell.ExecutionResult, executionError error) {
				require.NoError(testInstance, executionError)
				require.Equal(testInstance, "ok", result.StandardOutput)
			},
		},
		{
			name:             "failure_exit_code",
			result:           execshell.ExecutionResult{StandardError: "fatal: remote unavailable", ExitCode: 128},
			expectedLogLevel: zap.WarnLevel,
			assertOutcome: func(testInstance *testing.T, _ execshell.ExecutionResult, executionError error) {
				var commandError execshell.CommandFailedError
				require.ErrorAs(testInstance, executionError, &commandError)
				require.Equal(testInstance, 128, commandError.Result.ExitCode)
				require.NotErrorIs(testInstance, executionError, context.Canceled)
			},
		},
		{
			name:             "runner_error",
			runnerError:      errors.New("runner completed with an error"),
			expectedLogLevel: zap.ErrorLevel,
			assertOutcome: func(testInstance *testing.T, _ execshell.ExecutionResult, executionError error) {
				var commandError execshell.CommandExecutionError
				require.ErrorAs(testInstance, executionError, &commandError)
				require.EqualError(testInstance, commandError.Cause, "runner completed with an error")
				require.NotErrorIs(testInstance, executionError, context.Canceled)
			},
		},
	}

	for _, testCase := range testCases {
		testInstance.Run(testCase.name, func(testInstance *testing.T) {
			observerCore, observerLogs := observer.New(zap.DebugLevel)
			logger := zap.New(observerCore)
			executionContext, cancelExecution := context.WithCancel(context.Background())
			recordingRunner := &recordingCommandRunner{
				executionResult: testCase.result,
				executionError:  testCase.runnerError,
				beforeReturn:    cancelExecution,
			}

			shellExecutor, creationError := execshell.NewShellExecutor(logger, recordingRunner, false)
			require.NoError(testInstance, creationError)

			result, executionError := shellExecutor.ExecuteGit(executionContext, execshell.CommandDetails{
				Arguments:        []string{"ls-remote", "--heads", "origin"},
				WorkingDirectory: testWorkingDirectoryConstant,
			})

			testCase.assertOutcome(testInstance, result, executionError)
			require.Len(testInstance, observerLogs.All(), 2)
			require.Equal(testInstance, testCase.expectedLogLevel, observerLogs.All()[1].Level)
		})
	}
}

func TestShellExecutorRedactsSensitiveFailureOutput(t *testing.T) {
	const endpoint = "https://fixture-user:fixture-placeholder@example.invalid/repository.git"
	for _, mode := range []struct {
		name          string
		humanReadable bool
	}{
		{name: "structured"},
		{name: "human-readable", humanReadable: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			core, logs := observer.New(zap.DebugLevel)
			runner := &recordingCommandRunner{executionResult: execshell.ExecutionResult{
				StandardOutput: "remote " + endpoint,
				StandardError:  "push rejected by " + endpoint,
				ExitCode:       1,
			}}
			executor, err := execshell.NewShellExecutor(zap.New(core), runner, mode.humanReadable)
			require.NoError(t, err)
			command := execshell.CommandDetails{
				Arguments: []string{"push", "configured-remote"}, WorkingDirectory: testWorkingDirectoryConstant,
				FailureOutputRedactions: []string{endpoint},
			}
			_, err = executor.ExecuteGit(t.Context(), command)
			var failure execshell.CommandFailedError
			require.ErrorAs(t, err, &failure)
			require.Equal(t, 1, failure.Result.ExitCode)
			require.Equal(t, "remote [redacted]", failure.Result.StandardOutput)
			require.Equal(t, "push rejected by [redacted]", failure.Result.StandardError)
			logged := logs.FilterLevelExact(zap.WarnLevel).All()
			require.Len(t, logged, 1)
			if mode.humanReadable {
				require.Contains(t, logged[0].Message, "push rejected by [redacted]")
			} else {
				require.Equal(t, "push rejected by [redacted]", logged[0].ContextMap()["stderr"])
			}

			runner.executionResult.ExitCode = 0
			result, err := executor.ExecuteGit(t.Context(), command)
			require.NoError(t, err)
			require.Equal(t, "remote "+endpoint, result.StandardOutput)
		})
	}
}

func TestShellExecutorHumanReadableLogging(testInstance *testing.T) {
	testCases := []struct {
		name             string
		runnerResult     execshell.ExecutionResult
		runnerError      error
		expectedMessages []string
		expectedLevels   []zapcore.Level
	}{
		{
			name:         testExecutionSuccessCaseNameConstant,
			runnerResult: execshell.ExecutionResult{StandardOutput: "ok", ExitCode: 0},
			expectedMessages: []string{
				"Running git --version (in .)",
				"Completed git --version (in .)",
			},
			expectedLevels: []zapcore.Level{zap.InfoLevel, zap.InfoLevel},
		},
		{
			name:         testExecutionFailureCaseNameConstant,
			runnerResult: execshell.ExecutionResult{StandardError: testStandardErrorOutputConstant, ExitCode: 1},
			expectedMessages: []string{
				"Running git --version (in .)",
				"git --version (in .) failed with exit code 1: failure",
			},
			expectedLevels: []zapcore.Level{zap.InfoLevel, zap.WarnLevel},
		},
		{
			name:        testExecutionRunnerErrorCaseNameConstant,
			runnerError: errors.New(testRunnerFailureMessageConstant),
			expectedMessages: []string{
				"Running git --version (in .)",
				testGitRunnerErrorMessageConstant,
			},
			expectedLevels: []zapcore.Level{zap.InfoLevel, zap.ErrorLevel},
		},
	}

	for _, testCase := range testCases {
		testInstance.Run(testCase.name, func(testInstance *testing.T) {
			observerCore, observedLogs := observer.New(zap.InfoLevel)
			logger := zap.New(observerCore)

			recordingRunner := &recordingCommandRunner{
				executionResult: testCase.runnerResult,
				executionError:  testCase.runnerError,
			}

			shellExecutor, creationError := execshell.NewShellExecutor(logger, recordingRunner, true)
			require.NoError(testInstance, creationError)

			commandDetails := execshell.CommandDetails{Arguments: []string{testCommandArgumentConstant}, WorkingDirectory: testWorkingDirectoryConstant}
			_, _ = shellExecutor.ExecuteGit(context.Background(), commandDetails)

			capturedLogs := observedLogs.All()
			require.Len(testInstance, capturedLogs, len(testCase.expectedMessages))
			for logIndex := range capturedLogs {
				require.Equal(testInstance, testCase.expectedMessages[logIndex], capturedLogs[logIndex].Message)
				require.Equal(testInstance, testCase.expectedLevels[logIndex], capturedLogs[logIndex].Level)
			}
		})
	}
}

func TestCommandFailedErrorIncludesArgumentsAndStandardError(testInstance *testing.T) {
	commandError := execshell.CommandFailedError{
		Command: execshell.ShellCommand{
			Name: execshell.CommandGit,
			Details: execshell.CommandDetails{
				Arguments: []string{"push", "--set-upstream", "origin", "feature/docs"},
			},
		},
		Result: execshell.ExecutionResult{
			ExitCode:      1,
			StandardError: "fatal: unable to access 'https://example.com/repo.git/': Could not resolve host: example.com\nhint: check your DNS\nretrying after 2 seconds\n",
		},
	}

	require.Equal(
		testInstance,
		"git command exited with code 1 (push --set-upstream origin feature/docs): fatal: unable to access 'https://example.com/repo.git/': Could not resolve host: example.com | hint: check your DNS | retrying after 2 seconds",
		commandError.Error(),
	)
}

func TestCommandFailedErrorOmitsOptionalDetailsWhenUnavailable(testInstance *testing.T) {
	commandError := execshell.CommandFailedError{
		Command: execshell.ShellCommand{Name: execshell.CommandGit},
		Result:  execshell.ExecutionResult{ExitCode: 2},
	}

	require.Equal(testInstance, "git command exited with code 2", commandError.Error())
}

func TestCommandFailedErrorOmitsBlankStderrLines(testInstance *testing.T) {
	commandError := execshell.CommandFailedError{
		Command: execshell.ShellCommand{
			Name: execshell.CommandGit,
			Details: execshell.CommandDetails{
				Arguments: []string{"push", "--set-upstream", "origin", "automation/branch"},
			},
		},
		Result: execshell.ExecutionResult{
			ExitCode:      128,
			StandardError: "ERROR: Repository not found.\n\nfatal: Could not read from remote repository.\n\n",
		},
	}

	require.Equal(
		testInstance,
		"git command exited with code 128 (push --set-upstream origin automation/branch): ERROR: Repository not found. | fatal: Could not read from remote repository.",
		commandError.Error(),
	)
}

func TestShellExecutorInjectsGitHubTokenFromConfigurationContext(testInstance *testing.T) {
	observerCore, _ := observer.New(zap.DebugLevel)
	logger := zap.New(observerCore)

	recordingRunner := &recordingCommandRunner{
		executionResult: execshell.ExecutionResult{ExitCode: 0},
	}

	shellExecutor, creationError := execshell.NewShellExecutor(logger, recordingRunner, false)
	require.NoError(testInstance, creationError)

	executionContext := githubauth.WithCredential(context.Background(), "config-token")
	_, executionError := shellExecutor.ExecuteGitHubCLI(executionContext, execshell.CommandDetails{Arguments: []string{"status"}})
	require.NoError(testInstance, executionError)

	require.Len(testInstance, recordingRunner.recordedCommands, 1)
	environment := recordingRunner.recordedCommands[0].Details.EnvironmentVariables
	require.Equal(testInstance, "config-token", environment[githubauth.EnvGitHubCLIToken])
	require.Equal(testInstance, "config-token", environment[githubauth.EnvGitHubToken])
}

func TestShellExecutorPreservesExplicitGitHubToken(testInstance *testing.T) {
	observerCore, _ := observer.New(zap.DebugLevel)
	logger := zap.New(observerCore)

	recordingRunner := &recordingCommandRunner{
		executionResult: execshell.ExecutionResult{ExitCode: 0},
	}

	shellExecutor, creationError := execshell.NewShellExecutor(logger, recordingRunner, false)
	require.NoError(testInstance, creationError)

	details := execshell.CommandDetails{
		Arguments: []string{"status"},
		EnvironmentVariables: map[string]string{
			githubauth.EnvGitHubCLIToken: "existing-token",
		},
	}

	_, executionError := shellExecutor.ExecuteGitHubCLI(context.Background(), details)
	require.NoError(testInstance, executionError)

	require.Len(testInstance, recordingRunner.recordedCommands, 1)
	environment := recordingRunner.recordedCommands[0].Details.EnvironmentVariables
	require.Equal(testInstance, "existing-token", environment[githubauth.EnvGitHubCLIToken])
	require.Equal(testInstance, "existing-token", environment[githubauth.EnvGitHubToken])
}

func TestShellExecutorFailsWithoutTokenForCriticalGitHubCommand(testInstance *testing.T) {
	observerCore, _ := observer.New(zap.DebugLevel)
	logger := zap.New(observerCore)

	recordingRunner := &recordingCommandRunner{}

	shellExecutor, creationError := execshell.NewShellExecutor(logger, recordingRunner, false)
	require.NoError(testInstance, creationError)

	_, executionError := shellExecutor.ExecuteGitHubCLI(context.Background(), execshell.CommandDetails{Arguments: []string{"status"}})
	require.Error(testInstance, executionError)

	missingToken, ok := githubauth.IsMissingTokenError(executionError)
	require.True(testInstance, ok)
	require.True(testInstance, missingToken.CriticalRequirement())
	require.Equal(testInstance, 0, len(recordingRunner.recordedCommands))
}

func TestShellExecutorWarnsButRunsWithoutTokenForOptionalGitHubCommand(testInstance *testing.T) {
	observerCore, logs := observer.New(zap.DebugLevel)
	logger := zap.New(observerCore)

	recordingRunner := &recordingCommandRunner{}

	shellExecutor, creationError := execshell.NewShellExecutor(logger, recordingRunner, false)
	require.NoError(testInstance, creationError)

	_, executionError := shellExecutor.ExecuteGitHubCLI(context.Background(), execshell.CommandDetails{
		Arguments:              []string{"status"},
		GitHubTokenRequirement: githubauth.TokenOptional,
	})
	require.NoError(testInstance, executionError)

	require.Equal(testInstance, 1, len(recordingRunner.recordedCommands))

	capturedLogs := logs.All()
	require.GreaterOrEqual(testInstance, len(capturedLogs), 1)
	require.Contains(testInstance, capturedLogs[0].Message, "GitHub token missing; proceeding without explicit token")
	require.Equal(testInstance, zap.WarnLevel, capturedLogs[0].Level)
}

func TestShellExecutorHumanReadableLoggingForGitHubRepoView(testInstance *testing.T) {
	testCases := []struct {
		name             string
		runnerResult     execshell.ExecutionResult
		runnerError      error
		expectedMessages []string
		expectedLevels   []zapcore.Level
	}{
		{
			name:         testExecutionSuccessCaseNameConstant,
			runnerResult: execshell.ExecutionResult{ExitCode: 0},
			expectedMessages: []string{
				testGitHubRepoViewSuccessMessageConstant,
			},
			expectedLevels: []zapcore.Level{zap.InfoLevel},
		},
		{
			name: testExecutionFailureCaseNameConstant,
			runnerResult: execshell.ExecutionResult{
				StandardError: testStandardErrorOutputConstant,
				ExitCode:      1,
			},
			expectedMessages: []string{
				testGitHubRepoViewFailureMessageConstant,
			},
			expectedLevels: []zapcore.Level{zap.WarnLevel},
		},
		{
			name:        testExecutionRunnerErrorCaseNameConstant,
			runnerError: errors.New(testRunnerFailureMessageConstant),
			expectedMessages: []string{
				testGitHubRepoViewExecutionFailureMessageConstant,
			},
			expectedLevels: []zapcore.Level{zap.ErrorLevel},
		},
	}

	for _, testCase := range testCases {
		testInstance.Run(testCase.name, func(testInstance *testing.T) {
			observerCore, observedLogs := observer.New(zap.InfoLevel)
			logger := zap.New(observerCore)

			recordingRunner := &recordingCommandRunner{
				executionResult: testCase.runnerResult,
				executionError:  testCase.runnerError,
			}

			shellExecutor, creationError := execshell.NewShellExecutor(logger, recordingRunner, true)
			require.NoError(testInstance, creationError)

			commandDetails := execshell.CommandDetails{
				Arguments: []string{
					testGitHubRepoViewPrimaryArgumentConstant,
					testGitHubRepoViewSubcommandConstant,
					testGitHubRepositoryArgumentConstant,
				},
			}

			executionContext := githubauth.WithCredential(context.Background(), "test-token")
			_, _ = shellExecutor.ExecuteGitHubCLI(executionContext, commandDetails)

			capturedLogs := observedLogs.All()
			require.Len(testInstance, capturedLogs, len(testCase.expectedMessages))
			for logIndex := range capturedLogs {
				require.Equal(testInstance, testCase.expectedMessages[logIndex], capturedLogs[logIndex].Message)
				require.Equal(testInstance, testCase.expectedLevels[logIndex], capturedLogs[logIndex].Level)
			}
		})
	}
}

func TestShellExecutorWrappersSetCommandNames(testInstance *testing.T) {
	observerCore, _ := observer.New(zap.DebugLevel)
	logger := zap.New(observerCore)

	testCases := []struct {
		name            string
		invoke          func(executor *execshell.ShellExecutor) error
		expectedCommand execshell.CommandName
	}{
		{
			name: testGitWrapperCaseNameConstant,
			invoke: func(executor *execshell.ShellExecutor) error {
				_, executionError := executor.ExecuteGit(context.Background(), execshell.CommandDetails{})
				return executionError
			},
			expectedCommand: execshell.CommandGit,
		},
		{
			name: testGitHubWrapperCaseNameConstant,
			invoke: func(executor *execshell.ShellExecutor) error {
				executionContext := githubauth.WithCredential(context.Background(), "test-token")
				_, executionError := executor.ExecuteGitHubCLI(executionContext, execshell.CommandDetails{})
				return executionError
			},
			expectedCommand: execshell.CommandGitHub,
		},
		{
			name: testCurlWrapperCaseNameConstant,
			invoke: func(executor *execshell.ShellExecutor) error {
				_, executionError := executor.ExecuteCurl(context.Background(), execshell.CommandDetails{})
				return executionError
			},
			expectedCommand: execshell.CommandCurl,
		},
	}

	for _, testCase := range testCases {
		testInstance.Run(testCase.name, func(testInstance *testing.T) {
			recordingRunner := &recordingCommandRunner{
				executionResult: execshell.ExecutionResult{ExitCode: 1},
			}

			executor, creationError := execshell.NewShellExecutor(logger, recordingRunner, false)
			require.NoError(testInstance, creationError)

			executionError := testCase.invoke(executor)
			require.Error(testInstance, executionError)
			require.Len(testInstance, recordingRunner.recordedCommands, 1)
			recordedCommand := recordingRunner.recordedCommands[0]
			require.Equal(testInstance, testCase.expectedCommand, recordedCommand.Name)
		})
	}
}
