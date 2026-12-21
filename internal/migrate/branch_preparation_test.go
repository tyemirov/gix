package migrate

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/gitrepo"
)

var (
	publishedSource = strings.Repeat("1", 40)
	publishedTarget = strings.Repeat("2", 40)
	privateTarget   = strings.Repeat("3", 40)
)

type promotionExecutor struct {
	stubCommandExecutor
	commands     []string
	refs         map[string]string
	ancestors    map[string]bool
	failCommand  string
	afterCommand func(string, map[string]string)
	historyDepth string
}

func (executor *promotionExecutor) ExecuteGit(_ context.Context, details execshell.CommandDetails) (execshell.ExecutionResult, error) {
	arguments := details.Arguments
	command := strings.Join(arguments, " ")
	executor.commands = append(executor.commands, command)
	if executor.failCommand != "" && strings.HasPrefix(command, executor.failCommand) {
		return execshell.ExecutionResult{}, errors.New("injected Git failure")
	}
	output := ""
	different := execshell.CommandFailedError{Result: execshell.ExecutionResult{ExitCode: 1}}
	switch arguments[0] {
	case "ls-remote":
		output = executor.refs["refs/remotes/origin/master"] + "\trefs/heads/master\n"
	case "show-ref":
		if executor.refs[arguments[len(arguments)-1]] == "" {
			return execshell.ExecutionResult{}, different
		}
	case "rev-parse":
		if arguments[1] == "--is-shallow-repository" {
			output = executor.historyDepth + "\n"
			break
		}
		reference := strings.TrimSuffix(arguments[len(arguments)-1], "^{commit}")
		output = executor.refs[reference]
	case "merge-base":
		ancestor := arguments[2]
		if commit, exists := executor.refs[ancestor]; exists {
			ancestor = commit
		}
		if ancestor != arguments[3] && !executor.ancestors[ancestor+" "+arguments[3]] {
			return execshell.ExecutionResult{}, different
		}
	case "branch":
		executor.refs["refs/heads/master"] = arguments[2]
	case "checkout":
		executor.refs["HEAD"] = executor.refs["refs/heads/master"]
	case "merge":
		executor.refs["HEAD"] = arguments[len(arguments)-1]
		executor.refs["refs/heads/master"] = executor.refs["HEAD"]
	case "push":
		executor.refs["refs/remotes/origin/master"] = strings.Split(arguments[len(arguments)-1], ":")[0]
	}
	if executor.afterCommand != nil {
		executor.afterCommand(arguments[0], executor.refs)
	}
	return execshell.ExecutionResult{StandardOutput: output}, nil
}

func newPromotionExecutor() *promotionExecutor {
	return &promotionExecutor{
		refs: map[string]string{
			"refs/heads/master":          publishedTarget,
			"refs/heads/main":            publishedSource,
			"refs/remotes/origin/master": publishedTarget,
			"refs/remotes/origin/main":   publishedSource,
		},
		ancestors:    map[string]bool{publishedTarget + " " + publishedSource: true},
		historyDepth: "false",
	}
}

func runPromotionPreparation(testInstance *testing.T, executor *promotionExecutor) error {
	testInstance.Helper()
	manager, managerError := gitrepo.NewRepositoryManager(executor)
	require.NoError(testInstance, managerError)
	_, preparationError := prepareTargetBranch(testInstance.Context(), manager, executor, MigrationOptions{
		RepositoryPath: testInstance.TempDir(), RepositoryRemoteName: "origin",
		SourceBranch: "main", TargetBranch: "master", PushUpdates: true,
	})
	return preparationError
}

func TestPrepareTargetBranchAdvancesPublishedAncestor(testInstance *testing.T) {
	executor := newPromotionExecutor()
	executor.refs["refs/heads/main"] = privateTarget
	require.NoError(testInstance, runPromotionPreparation(testInstance, executor))
	require.Equal(testInstance, publishedSource, executor.refs["HEAD"])
	require.Equal(testInstance, publishedSource, executor.refs["refs/remotes/origin/master"])
	require.Contains(testInstance, executor.commands, "push origin "+publishedSource+":refs/heads/master")
}

func TestPrepareTargetBranchUsesPublishedHistory(testInstance *testing.T) {
	for _, scenario := range []struct {
		name                                string
		localTarget, remoteTarget, expected string
	}{
		{"missing local target", "", publishedTarget, publishedSource},
		{"local target behind remote", publishedTarget, publishedSource, publishedSource},
		{"unrelated target history", privateTarget, privateTarget, privateTarget},
		{"distinct published target without local checkout", "", privateTarget, privateTarget},
	} {
		testInstance.Run(scenario.name, func(testInstance *testing.T) {
			executor := newPromotionExecutor()
			executor.refs["refs/heads/master"] = scenario.localTarget
			executor.refs["refs/remotes/origin/master"] = scenario.remoteTarget
			require.NoError(testInstance, runPromotionPreparation(testInstance, executor))
			require.Equal(testInstance, scenario.expected, executor.refs["HEAD"])
			require.Equal(testInstance, scenario.expected, executor.refs["refs/remotes/origin/master"])
			if scenario.expected == scenario.remoteTarget {
				require.NotContains(testInstance, strings.Join(executor.commands, "\n"), "push ")
			}
		})
	}
}

func TestPrepareTargetBranchPreservesUnpublishedTarget(testInstance *testing.T) {
	executor := newPromotionExecutor()
	executor.refs["refs/heads/master"] = privateTarget
	require.ErrorContains(testInstance, runPromotionPreparation(testInstance, executor), "local target master")
	require.Equal(testInstance, privateTarget, executor.refs["refs/heads/master"])
	require.Equal(testInstance, publishedTarget, executor.refs["refs/remotes/origin/master"])
	require.NotContains(testInstance, executor.commands, "checkout master")
}

func TestPrepareTargetBranchRequiresCompleteHistory(testInstance *testing.T) {
	for _, scenario := range []struct{ name, historyDepth, expectedError string }{
		{"shallow clone", "true", "is a shallow clone"},
		{"unexpected depth output", "maybe", "unexpected output \"maybe\""},
	} {
		testInstance.Run(scenario.name, func(testInstance *testing.T) {
			executor := newPromotionExecutor()
			executor.historyDepth = scenario.historyDepth
			require.ErrorContains(testInstance, runPromotionPreparation(testInstance, executor), scenario.expectedError)
			require.Equal(testInstance, publishedTarget, executor.refs["refs/heads/master"])
			require.Equal(testInstance, publishedTarget, executor.refs["refs/remotes/origin/master"])
			for _, command := range executor.commands {
				require.NotRegexp(testInstance, "^(fetch|checkout|merge|branch|push) ", command)
			}
		})
	}
}

func TestPrepareTargetBranchStopsOnGitFailure(testInstance *testing.T) {
	for _, command := range []string{
		"ls-remote", "rev-parse --is-shallow-repository", "fetch", "show-ref", "branch master", "checkout master", "merge --ff-only", "push",
		"rev-parse --verify --end-of-options refs/remotes/origin/main",
		"rev-parse --verify --end-of-options refs/remotes/origin/master",
		"rev-parse --verify --end-of-options HEAD",
		"merge-base --is-ancestor " + publishedTarget, "merge-base --is-ancestor refs/heads/master",
	} {
		testInstance.Run(command, func(testInstance *testing.T) {
			executor := newPromotionExecutor()
			if command == "branch master" {
				delete(executor.refs, "refs/heads/master")
			}
			executor.failCommand = command
			require.ErrorContains(testInstance, runPromotionPreparation(testInstance, executor), "injected Git failure")
			require.Equal(testInstance, publishedTarget, executor.refs["refs/remotes/origin/master"])
		})
	}
}

func TestPrepareTargetBranchDetectsConcurrentUpdates(testInstance *testing.T) {
	for _, scenario := range []struct{ operation, reference string }{
		{"merge", "HEAD"},
		{"push", "refs/remotes/origin/main"},
		{"push", "refs/remotes/origin/master"},
	} {
		testInstance.Run(scenario.reference, func(testInstance *testing.T) {
			executor := newPromotionExecutor()
			executor.afterCommand = func(operation string, refs map[string]string) {
				if operation == scenario.operation {
					refs[scenario.reference] = privateTarget
				}
			}
			require.ErrorContains(testInstance, runPromotionPreparation(testInstance, executor), "changed during promotion")
		})
	}
	testInstance.Run("verification fetch failed", func(testInstance *testing.T) {
		executor := newPromotionExecutor()
		executor.afterCommand = func(operation string, _ map[string]string) {
			if operation == "push" {
				executor.failCommand = "fetch"
			}
		}
		require.ErrorContains(testInstance, runPromotionPreparation(testInstance, executor), "injected Git failure")
	})
}

func TestPrepareTargetBranchReportsLocalFailures(testInstance *testing.T) {
	for _, command := range []string{"show-ref", "branch master", "checkout master"} {
		testInstance.Run(command, func(testInstance *testing.T) {
			executor := newPromotionExecutor()
			delete(executor.refs, "refs/heads/master")
			executor.failCommand = command
			manager, managerError := gitrepo.NewRepositoryManager(executor)
			require.NoError(testInstance, managerError)
			_, preparationError := prepareTargetBranch(testInstance.Context(), manager, executor, MigrationOptions{
				RepositoryPath: testInstance.TempDir(), SourceBranch: "main", TargetBranch: "master",
			})
			require.ErrorContains(testInstance, preparationError, "injected Git failure")
			require.NotContains(testInstance, strings.Join(executor.commands, "\n"), "push ")
		})
	}
}
