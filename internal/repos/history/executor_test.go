package history_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/repos/filesystem"
	"github.com/tyemirov/gix/internal/repos/history"
	"github.com/tyemirov/gix/internal/repos/shared"
)

func TestHistoryStopsAfterBoundaryFailures(t *testing.T) {
	for _, scenario := range []struct {
		name             string
		arguments        []string
		forbiddenCommand string
	}{
		{name: "ignore commit failed", arguments: []string{"commit", "-m", "chore: ignore purged paths"}, forbiddenCommand: "filter-repo"},
		{name: "history inspection failed", arguments: []string{"rev-list", "--all", "--", "secrets.txt"}, forbiddenCommand: "filter-repo"},
		{name: "remote restoration failed", arguments: []string{"remote", "add", "origin", "https://github.com/example/repo.git"}, forbiddenCommand: "push"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			executor := newScriptedGitExecutor()
			executor.setResponse([]string{"rev-list", "--all", "--", "secrets.txt"}, execshell.ExecutionResult{StandardOutput: "abcd\n"})
			boundaryError := errors.New(scenario.name)
			executor.setError(scenario.arguments, func(execshell.CommandDetails) error { return boundaryError })
			output := &strings.Builder{}
			service := history.NewExecutor(history.Dependencies{GitExecutor: executor, RepositoryManager: stubRepositoryManager{remoteURL: "https://github.com/example/repo.git"}, FileSystem: filesystem.OSFileSystem{}, Output: output})
			path, err := shared.NewRepositoryPath(t.TempDir())
			require.NoError(t, err)
			remote, err := shared.NewRemoteName("origin")
			require.NoError(t, err)
			err = service.Execute(context.Background(), buildHistoryOptions(t, path, []string{"secrets.txt"}, &remote, true, true, false))
			require.ErrorIs(t, err, boundaryError)
			for _, command := range executor.commands {
				require.NotEqual(t, scenario.forbiddenCommand, command.Arguments[0])
			}
			require.NotContains(t, output.String(), "HISTORY-PURGE:")
		})
	}
}

func TestHistoryRejectsUnverifiedPublicationDestinationsBeforeMutation(t *testing.T) {
	for _, scenario := range []struct {
		name        string
		fetch, push string
	}{
		{name: "distinct push repository", fetch: "https://github.com/example/repo.git\n", push: "https://github.com/other/repo.git\n"},
		{name: "multiple push URLs", fetch: "https://github.com/example/repo.git\n", push: "https://github.com/example/repo.git\nhttps://github.com/other/repo.git\n"},
		{name: "multiple fetch URLs", fetch: "https://github.com/example/repo.git\nhttps://github.com/other/repo.git\n", push: "https://github.com/example/repo.git\n"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			executor := newScriptedGitExecutor()
			executor.setResponse([]string{"remote", "get-url", "--all", "origin"}, execshell.ExecutionResult{StandardOutput: scenario.fetch})
			executor.setResponse([]string{"remote", "get-url", "--push", "--all", "origin"}, execshell.ExecutionResult{StandardOutput: scenario.push})
			service := history.NewExecutor(history.Dependencies{GitExecutor: executor, RepositoryManager: stubRepositoryManager{remoteURL: "https://github.com/example/repo.git"}, FileSystem: filesystem.OSFileSystem{}})
			path, err := shared.NewRepositoryPath(t.TempDir())
			require.NoError(t, err)
			remote, err := shared.NewRemoteName("origin")
			require.NoError(t, err)
			err = service.Execute(context.Background(), buildHistoryOptions(t, path, []string{"secrets.txt"}, &remote, true, true, false))
			require.Error(t, err)
			for _, command := range executor.commands {
				require.NotContains(t, []string{"fetch", "add", "commit", "filter-repo", "push"}, command.Arguments[0])
			}
		})
	}
}

func TestHistoryReportsPublishedBranchesWhenTagPublicationFails(t *testing.T) {
	executor := newScriptedGitExecutor()
	executor.setResponse([]string{"rev-list", "--all", "--", "secrets.txt"}, execshell.ExecutionResult{StandardOutput: "abcd\n"})
	executor.setResponse([]string{"push", "--force", "--atomic", "--no-follow-tags", "--porcelain", "--all", "origin"}, execshell.ExecutionResult{
		StandardOutput: " \trefs/heads/source:refs/heads/main\t1111111..2222222\n=\trefs/heads/current:refs/heads/current\t[up to date]\nDone\n",
	})
	publicationError := fmt.Errorf("tag publication rejected: %w", execshell.CommandFailedError{Result: execshell.ExecutionResult{
		ExitCode: 1,
		StandardOutput: "To origin\n+\trefs/tags/source:refs/tags/accepted\t1111111...2222222 (forced update)\n" +
			"!\trefs/tags/review:refs/tags/review\t[remote rejected]\n=\trefs/tags/current:refs/tags/current\t[up to date]\n" +
			"malformed record\n*\trefs/tags/new:refs/tags/new\t[new tag]\n*\trefs/tags/short:refs/tags/truncated",
		StandardError: "error: failed to push some refs\n",
	}})
	executor.setError([]string{"push", "--force", "--atomic", "--no-follow-tags", "--porcelain", "--tags", "origin"}, func(execshell.CommandDetails) error { return publicationError })
	service := history.NewExecutor(history.Dependencies{GitExecutor: executor, RepositoryManager: stubRepositoryManager{remoteURL: "https://github.com/example/repo.git"}, FileSystem: filesystem.OSFileSystem{}})
	path, err := shared.NewRepositoryPath(t.TempDir())
	require.NoError(t, err)
	remote, err := shared.NewRemoteName("origin")
	require.NoError(t, err)
	err = service.Execute(context.Background(), buildHistoryOptions(t, path, []string{"secrets.txt"}, &remote, true, true, false))
	require.ErrorIs(t, err, publicationError)
	require.ErrorContains(t, err, "branches_published=true tags_published=false")
	require.ErrorContains(t, err, `confirmed_changed_refs=["refs/heads/main" "refs/tags/accepted" "refs/tags/new"]`)
	require.ErrorContains(t, err, "Git did not confirm the remote outcome for the tag group")
	var partial history.PublicationError
	require.ErrorAs(t, err, &partial)
	require.True(t, partial.BranchesPublished)
	require.False(t, partial.TagsPublished)
	require.Equal(t, []string{"refs/heads/main", "refs/tags/accepted", "refs/tags/new"}, partial.ConfirmedChangedRefs)
}

func TestHistoryReportsBranchOutcomeAfterFailedPush(t *testing.T) {
	for _, scenario := range []struct {
		name        string
		output      string
		stderr      string
		unconfirmed bool
		changedRefs []string
	}{
		{name: "remote lacks atomic support", stderr: "fatal: the receiving end does not support --atomic push", unconfirmed: true},
		{name: "truncated status", output: "To origin\n \trefs/heads/main:refs/heads/main", stderr: "fatal: the remote end hung up unexpectedly", unconfirmed: true},
		{name: "unchanged and rejected refs", output: "To origin\n=\trefs/heads/main:refs/heads/main\t[up to date]\n!\trefs/heads/review:refs/heads/review\t[remote rejected]\nDone\n", stderr: "error: failed to push some refs"},
		{name: "acknowledged update followed by remote failure", output: "To origin\n+\trefs/heads/main:refs/heads/main\t1111111...2222222 (forced update)\n!\trefs/heads/review:refs/heads/review\t[remote failure] (remote failed to report status)\nDone\n", stderr: "error: failed to push some refs", unconfirmed: true, changedRefs: []string{"refs/heads/main"}},
		{name: "unchanged ref alone", output: "To origin\n=\trefs/heads/main:refs/heads/main\t[up to date]\nDone\n", stderr: "error: failed to push some refs", unconfirmed: true},
		{name: "unterminated accepted-looking status", output: "To origin\n!\trefs/heads/review:refs/heads/review\t[rejected] (stale info)\n*\trefs/heads/main:refs/heads/main\t[new branch]", stderr: "fatal: the remote end hung up unexpectedly", unconfirmed: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			executor := newScriptedGitExecutor()
			executor.setResponse([]string{"rev-list", "--all", "--", "secrets.txt"}, execshell.ExecutionResult{StandardOutput: "abcd\n"})
			command := []string{"push", "--force", "--atomic", "--no-follow-tags", "--porcelain", "--all", "origin"}
			executor.setError(command, func(details execshell.CommandDetails) error {
				return execshell.CommandFailedError{
					Command: execshell.ShellCommand{Name: execshell.CommandGit, Details: details},
					Result:  execshell.ExecutionResult{ExitCode: 128, StandardOutput: scenario.output, StandardError: scenario.stderr},
				}
			})
			service := history.NewExecutor(history.Dependencies{GitExecutor: executor, RepositoryManager: stubRepositoryManager{remoteURL: "https://github.com/example/repo.git"}, FileSystem: filesystem.OSFileSystem{}})
			path, err := shared.NewRepositoryPath(t.TempDir())
			require.NoError(t, err)
			remote, err := shared.NewRemoteName("origin")
			require.NoError(t, err)
			err = service.Execute(t.Context(), buildHistoryOptions(t, path, []string{"secrets.txt"}, &remote, true, true, false))
			var failure history.PublicationError
			require.ErrorAs(t, err, &failure)
			require.False(t, failure.BranchesPublished)
			require.False(t, failure.TagsPublished)
			require.Equal(t, scenario.changedRefs, failure.ConfirmedChangedRefs)
			const unconfirmedText = "Git did not confirm the remote outcome for the branch group"
			if scenario.unconfirmed {
				require.ErrorContains(t, err, unconfirmedText)
			} else {
				require.NotContains(t, err.Error(), unconfirmedText)
			}
			require.ErrorContains(t, err, scenario.stderr)
			var cause execshell.CommandFailedError
			require.ErrorAs(t, err, &cause)
			require.Equal(t, 128, cause.Result.ExitCode)
			require.NotEmpty(t, executor.commands)
			require.Equal(t, command, executor.commands[len(executor.commands)-1].Arguments)
		})
	}
}

func TestHistoryRevalidatesRestoredEndpointsBeforePublication(t *testing.T) {
	executor := newScriptedGitExecutor()
	executor.setResponse([]string{"rev-list", "--all", "--", "secrets.txt"}, execshell.ExecutionResult{StandardOutput: "abcd\n"})
	executor.setError([]string{"filter-repo", "--path", "secrets.txt", "--invert-paths", "--prune-empty", "always", "--force"}, func(execshell.CommandDetails) error {
		executor.setResponse([]string{"remote", "get-url", "--push", "--all", "origin"}, execshell.ExecutionResult{StandardOutput: "https://github.com/changed/repository.git\n"})
		return nil
	})
	service := history.NewExecutor(history.Dependencies{GitExecutor: executor, RepositoryManager: stubRepositoryManager{remoteURL: "https://github.com/example/repo.git"}, FileSystem: filesystem.OSFileSystem{}})
	path, err := shared.NewRepositoryPath(t.TempDir())
	require.NoError(t, err)
	remote, err := shared.NewRemoteName("origin")
	require.NoError(t, err)
	err = service.Execute(context.Background(), buildHistoryOptions(t, path, []string{"secrets.txt"}, &remote, true, true, false))
	require.ErrorContains(t, err, "distinct or changed endpoint")
	for _, command := range executor.commands {
		require.NotEqual(t, "push", command.Arguments[0])
	}
}

func buildHistoryOptions(
	t *testing.T,
	repo shared.RepositoryPath,
	paths []string,
	remoteName *shared.RemoteName,
	push bool,
	restore bool,
	pushMissing bool,
) history.Options {
	t.Helper()

	segments, segmentsError := history.NewPaths(paths)
	require.NoError(t, segmentsError)

	options, optionsError := history.NewOptions(repo, segments, remoteName, push, restore, pushMissing)
	require.NoError(t, optionsError)

	return options
}

type scriptedGitExecutor struct {
	responses      map[string]execshell.ExecutionResult
	errorFactories map[string]func(execshell.CommandDetails) error
	commands       []execshell.CommandDetails
	contexts       []context.Context
	contextErrors  []error
}

func newScriptedGitExecutor() *scriptedGitExecutor {
	return &scriptedGitExecutor{
		responses: map[string]execshell.ExecutionResult{
			"remote get-url --all origin":        {StandardOutput: "https://github.com/example/repo.git\n"},
			"remote get-url --push --all origin": {StandardOutput: "https://github.com/example/repo.git\n"},
		},
		errorFactories: map[string]func(execshell.CommandDetails) error{},
	}
}

func commandKey(arguments []string) string {
	return strings.Join(arguments, " ")
}

func (executor *scriptedGitExecutor) setResponse(arguments []string, result execshell.ExecutionResult) {
	executor.responses[commandKey(arguments)] = result
}

func (executor *scriptedGitExecutor) setError(arguments []string, factory func(execshell.CommandDetails) error) {
	executor.errorFactories[commandKey(arguments)] = factory
}

func (executor *scriptedGitExecutor) ExecuteGit(ctx context.Context, details execshell.CommandDetails) (execshell.ExecutionResult, error) {
	executor.commands = append(executor.commands, details)
	executor.contexts = append(executor.contexts, ctx)
	executor.contextErrors = append(executor.contextErrors, ctx.Err())
	key := commandKey(details.Arguments)
	if factory, exists := executor.errorFactories[key]; exists {
		return execshell.ExecutionResult{}, factory(details)
	}
	if result, exists := executor.responses[key]; exists {
		return result, nil
	}
	return execshell.ExecutionResult{}, nil
}

func TestHistoryRestoresRemoteAfterCanceledRewrite(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	executor := newScriptedGitExecutor()
	executor.setResponse([]string{"rev-list", "--all", "--", "secrets.txt"}, execshell.ExecutionResult{StandardOutput: "abcd\n"})
	rewriteError := errors.New("rewrite interrupted after removing remote")
	executor.setError([]string{"filter-repo", "--path", "secrets.txt", "--invert-paths", "--prune-empty", "always", "--force"}, func(execshell.CommandDetails) error {
		cancel()
		return rewriteError
	})
	service := history.NewExecutor(history.Dependencies{GitExecutor: executor, RepositoryManager: stubRepositoryManager{remoteURL: "https://github.com/example/repo.git"}, FileSystem: filesystem.OSFileSystem{}})
	path, err := shared.NewRepositoryPath(t.TempDir())
	require.NoError(t, err)
	remote, err := shared.NewRemoteName("origin")
	require.NoError(t, err)
	err = service.Execute(ctx, buildHistoryOptions(t, path, []string{"secrets.txt"}, &remote, true, true, false))
	require.ErrorIs(t, err, rewriteError)
	restored := false
	for index, command := range executor.commands {
		if strings.Join(command.Arguments, " ") == "remote add origin https://github.com/example/repo.git" {
			restored = true
			require.NoError(t, executor.contextErrors[index])
			_, bounded := executor.contexts[index].Deadline()
			require.True(t, bounded)
		}
	}
	require.True(t, restored)
}

func (executor *scriptedGitExecutor) ExecuteGitHubCLI(context.Context, execshell.CommandDetails) (execshell.ExecutionResult, error) {
	return execshell.ExecutionResult{}, nil
}

type stubRepositoryManager struct {
	remoteURL string
}

func (manager stubRepositoryManager) CheckCleanWorktree(context.Context, string) (bool, error) {
	return true, nil
}

func (manager stubRepositoryManager) WorktreeStatus(context.Context, string) ([]string, error) {
	return nil, nil
}

func (manager stubRepositoryManager) GetCurrentBranch(context.Context, string) (string, error) {
	return "main", nil
}

func (manager stubRepositoryManager) GetRemoteURL(context.Context, string, string) (string, error) {
	return manager.remoteURL, nil
}

func (manager stubRepositoryManager) SetRemoteURL(context.Context, string, string, string) error {
	return nil
}

func TestExecutorSkipsWhenPathsMissing(testInstance *testing.T) {
	executor := newScriptedGitExecutor()
	executor.setResponse([]string{"rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"}, execshell.ExecutionResult{StandardOutput: "origin/main\n"})
	executor.setResponse([]string{"rev-list", "--all", "--", "secrets.txt"}, execshell.ExecutionResult{StandardOutput: ""})

	repoManager := stubRepositoryManager{remoteURL: "https://github.com/example/repo.git"}
	outputBuffer := &strings.Builder{}

	service := history.NewExecutor(history.Dependencies{
		GitExecutor:       executor,
		RepositoryManager: repoManager,
		FileSystem:        filesystem.OSFileSystem{},
		Output:            outputBuffer,
	})

	repoPath := testInstance.TempDir()
	repositoryPath, repositoryPathError := shared.NewRepositoryPath(repoPath)
	require.NoError(testInstance, repositoryPathError)
	remoteNameValue, remoteNameError := shared.NewRemoteName("origin")
	require.NoError(testInstance, remoteNameError)
	options := buildHistoryOptions(testInstance, repositoryPath, []string{"secrets.txt"}, &remoteNameValue, false, false, false)

	executionError := service.Execute(context.Background(), options)
	require.NoError(testInstance, executionError)

	commandHistory := make([][]string, 0, len(executor.commands))
	for _, details := range executor.commands {
		commandHistory = append(commandHistory, details.Arguments)
	}

	require.Contains(testInstance, commandHistory, []string{"fetch", "--prune", "--tags", "origin"})
	require.Contains(testInstance, commandHistory, []string{"add", ".gitignore"})
	require.Contains(testInstance, commandHistory, []string{"rev-list", "--all", "--", "secrets.txt"})
	require.Contains(testInstance, outputBuffer.String(), "HISTORY-SKIP")
}

func TestExecutorRunsFilterRepoAndPush(testInstance *testing.T) {
	executor := newScriptedGitExecutor()
	executor.setResponse([]string{"rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"}, execshell.ExecutionResult{StandardOutput: "origin/main\n"})
	executor.setResponse([]string{"rev-list", "--all", "--", "missing.txt"}, execshell.ExecutionResult{StandardOutput: ""})
	executor.setResponse([]string{"rev-list", "--all", "--", "secrets.txt"}, execshell.ExecutionResult{StandardOutput: "abcd1234\n"})
	executor.setResponse([]string{"for-each-ref", "--format=%(refname)", "refs/filter-repo/"}, execshell.ExecutionResult{StandardOutput: ""})
	executor.setResponse([]string{"remote"}, execshell.ExecutionResult{StandardOutput: "origin\n"})
	executor.setResponse([]string{"for-each-ref", "--format=%(refname)", "refs/heads/"}, execshell.ExecutionResult{StandardOutput: "refs/heads/main"})
	executor.setResponse([]string{"for-each-ref", "--format=%(upstream:short)", "refs/heads/main"}, execshell.ExecutionResult{StandardOutput: "origin/main\n"})
	executor.setResponse([]string{"show-ref", "--quiet", "refs/remotes/origin/main"}, execshell.ExecutionResult{})

	executor.setResponse([]string{"remote", "get-url", "--all", "origin"}, execshell.ExecutionResult{StandardOutput: "git@github.com:example/repo.git\n"})
	executor.setResponse([]string{"remote", "get-url", "--push", "--all", "origin"}, execshell.ExecutionResult{StandardOutput: "git@github.com:example/repo.git\n"})
	repoManager := stubRepositoryManager{remoteURL: "git@github.com:example/repo.git"}
	outputBuffer := &strings.Builder{}

	service := history.NewExecutor(history.Dependencies{
		GitExecutor:       executor,
		RepositoryManager: repoManager,
		FileSystem:        filesystem.OSFileSystem{},
		Output:            outputBuffer,
	})

	repoPath := testInstance.TempDir()
	repositoryPath, repositoryPathError := shared.NewRepositoryPath(repoPath)
	require.NoError(testInstance, repositoryPathError)
	options := buildHistoryOptions(testInstance, repositoryPath, []string{"missing.txt", "secrets.txt"}, nil, true, true, false)

	executionError := service.Execute(context.Background(), options)
	require.NoError(testInstance, executionError)
	require.Contains(testInstance, outputBuffer.String(), "HISTORY-PURGE")

	executedCommands := make([]string, 0, len(executor.commands))
	for _, details := range executor.commands {
		executedCommands = append(executedCommands, strings.Join(details.Arguments, " "))
	}

	require.Contains(testInstance, executedCommands, "fetch --prune --tags origin")
	require.Contains(testInstance, executedCommands, "filter-repo --path missing.txt --path secrets.txt --invert-paths --prune-empty always --force")
	require.Contains(testInstance, executedCommands, "push --force --atomic --no-follow-tags --porcelain --all origin")
	require.Contains(testInstance, executedCommands, "push --force --atomic --no-follow-tags --porcelain --tags origin")
}

func TestExecutorFailsWhenFetchingRemoteRefsFails(testInstance *testing.T) {
	executor := newScriptedGitExecutor()
	executor.setResponse([]string{"rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"}, execshell.ExecutionResult{StandardOutput: "origin/main\n"})
	executor.setError([]string{"fetch", "--prune", "--tags", "origin"}, func(details execshell.CommandDetails) error {
		return execshell.CommandFailedError{Command: execshell.ShellCommand{Name: execshell.CommandGit, Details: details}, Result: execshell.ExecutionResult{ExitCode: 128}}
	})

	repoManager := stubRepositoryManager{remoteURL: "https://github.com/example/repo.git"}
	outputBuffer := &strings.Builder{}

	service := history.NewExecutor(history.Dependencies{
		GitExecutor:       executor,
		RepositoryManager: repoManager,
		FileSystem:        filesystem.OSFileSystem{},
		Output:            outputBuffer,
	})

	repoPath := testInstance.TempDir()
	repositoryPath, repositoryPathError := shared.NewRepositoryPath(repoPath)
	require.NoError(testInstance, repositoryPathError)
	remoteNameValue, remoteNameError := shared.NewRemoteName("origin")
	require.NoError(testInstance, remoteNameError)
	options := buildHistoryOptions(testInstance, repositoryPath, []string{"secrets.txt"}, &remoteNameValue, false, false, false)

	executionError := service.Execute(context.Background(), options)
	require.Error(testInstance, executionError)
}
