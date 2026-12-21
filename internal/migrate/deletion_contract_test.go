package migrate

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/gitrepo"
	"go.uber.org/zap"
)

type localSourceSafetyExecutor struct {
	commands           [][]string
	occupyAfterPush    bool
	pushed             bool
	rejectNativeDelete bool
}

func (executor *localSourceSafetyExecutor) ExecuteGit(_ context.Context, command execshell.CommandDetails) (execshell.ExecutionResult, error) {
	executor.commands = append(executor.commands, command.Arguments)
	joined := strings.Join(command.Arguments, " ")
	if command.Arguments[0] == "branch" && executor.rejectNativeDelete {
		return execshell.ExecutionResult{}, errors.New("native Git preserved checked-out source branch")
	}
	if command.Arguments[0] == "push" {
		executor.pushed = true
	}
	if command.Arguments[0] == "for-each-ref" {
		occupancy := ""
		if executor.occupyAfterPush && executor.pushed {
			occupancy = "/tmp/operator-checkout"
		}
		return execshell.ExecutionResult{StandardOutput: strings.Repeat("2", 40) + "\x00" + occupancy + "\n"}, nil
	}
	if command.Arguments[0] == "rev-parse" {
		if strings.Contains(joined, "refs/heads/main") {
			return execshell.ExecutionResult{StandardOutput: strings.Repeat("2", 40) + "\n"}, nil
		}
		return execshell.ExecutionResult{StandardOutput: strings.Repeat("1", 40) + "\n"}, nil
	}
	if (command.Arguments[0] == "merge-base" || command.Arguments[0] == "diff") && strings.Contains(joined, strings.Repeat("2", 40)) {
		return execshell.ExecutionResult{}, execshell.CommandFailedError{Result: execshell.ExecutionResult{ExitCode: 1}}
	}
	return execshell.ExecutionResult{}, nil
}

func (*localSourceSafetyExecutor) ExecuteGitHubCLI(context.Context, execshell.CommandDetails) (execshell.ExecutionResult, error) {
	return execshell.ExecutionResult{}, nil
}

func TestDefaultMigrationPreservesUnpublishedLocalSource(t *testing.T) {
	executor := &localSourceSafetyExecutor{}
	result, err := verifyRemoteSourceDeletionSafety(context.Background(), executor, MigrationOptions{RepositoryPath: t.TempDir(), RepositoryRemoteName: "origin", SourceBranch: "main", TargetBranch: "master"})
	require.NoError(t, err)
	require.True(t, result.SourceChangesMissing, "local source changes must be checked independently from the remote source")
}

func TestDefaultMigrationUnknownPullRequestsBlockDeletion(t *testing.T) {
	manager, err := gitrepo.NewRepositoryManager(stubGitCommandExecutor{})
	require.NoError(t, err)
	service, err := NewService(ServiceDependencies{Logger: zap.NewNop(), RepositoryManager: manager, GitExecutor: stubCommandExecutor{}, GitHubClient: &recordingGitHubOperations{listError: errors.New("request failed")}})
	require.NoError(t, err)
	result, err := service.Execute(testGitHubContext(), MigrationOptions{RepositoryPath: t.TempDir(), RepositoryIdentifier: "owner/repo", RepositoryRemoteName: "origin", WorkflowsDirectory: ".github/workflows", SourceBranch: "main", TargetBranch: "master"})
	require.NoError(t, err)
	require.False(t, result.SafetyStatus.SafeToDelete)
}

func TestDefaultMigrationPreservesSourceCheckedOutDuringRemoteDeletion(t *testing.T) {
	executor := &localSourceSafetyExecutor{occupyAfterPush: true}
	service := &Service{gitExecutor: executor}
	result, err := service.deleteSourceBranch(context.Background(), MigrationOptions{RepositoryPath: t.TempDir(), RepositoryRemoteName: "origin", SourceBranch: "main", TargetBranch: "master"}, sourceDeletionSafety{SourceCommit: commitOID(strings.Repeat("1", 40)), LocalSourceCommit: commitOID(strings.Repeat("2", 40))})
	require.ErrorContains(t, err, "checked-out")
	require.True(t, result.remoteDeleted)
	require.False(t, result.localDeleted)
	for _, command := range executor.commands {
		require.NotEqual(t, "update-ref", command[0])
	}
}

func TestDefaultMigrationUsesNativeBranchDeletionProtection(t *testing.T) {
	executor := &localSourceSafetyExecutor{rejectNativeDelete: true}
	service := &Service{gitExecutor: executor}
	result, err := service.deleteSourceBranch(context.Background(), MigrationOptions{RepositoryPath: t.TempDir(), RepositoryRemoteName: "origin", SourceBranch: "main", TargetBranch: "master"}, sourceDeletionSafety{SourceCommit: commitOID(strings.Repeat("1", 40)), LocalSourceCommit: commitOID(strings.Repeat("2", 40))})
	require.ErrorContains(t, err, "native Git preserved")
	require.True(t, result.remoteDeleted)
	require.False(t, result.localDeleted)
	for _, command := range executor.commands {
		require.NotEqual(t, "update-ref", command[0])
	}
}

func TestSourceDeletionSafetyHandlesRemoteOnlySource(testInstance *testing.T) {
	options := MigrationOptions{RepositoryPath: testInstance.TempDir(), RepositoryRemoteName: "origin", SourceBranch: "main", TargetBranch: "master"}
	executor := newPromotionExecutor()
	delete(executor.refs, "refs/heads/main")
	executor.refs["refs/remotes/origin/master"] = publishedSource
	verified, verificationError := verifyRemoteSourceDeletionSafety(testInstance.Context(), executor, options)
	require.NoError(testInstance, verificationError)
	require.Equal(testInstance, commitOID(publishedSource), verified.SourceCommit)
	require.Empty(testInstance, verified.LocalSourceCommit)
	executor.failCommand = "show-ref"
	_, verificationError = verifyRemoteSourceDeletionSafety(testInstance.Context(), executor, options)
	require.ErrorContains(testInstance, verificationError, "injected Git failure")
}

func TestSourceDeletionSafetyReportsGitFailures(testInstance *testing.T) {
	for _, command := range []string{
		"fetch",
		"merge-base --is-ancestor " + publishedSource,
		"rev-parse --verify --end-of-options refs/heads/main",
		"merge-base --is-ancestor " + privateTarget,
	} {
		testInstance.Run(command, func(testInstance *testing.T) {
			executor := newPromotionExecutor()
			executor.refs["refs/heads/main"] = privateTarget
			executor.failCommand = command
			_, verificationError := verifyRemoteSourceDeletionSafety(testInstance.Context(), executor, MigrationOptions{
				RepositoryPath: testInstance.TempDir(), RepositoryRemoteName: "origin", SourceBranch: "main", TargetBranch: "master",
			})
			require.ErrorContains(testInstance, verificationError, "injected Git failure")
		})
	}
}
