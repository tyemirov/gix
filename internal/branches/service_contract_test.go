package branches_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tyemirov/gix/internal/branches"
	"github.com/tyemirov/gix/internal/execshell"
)

type cleanupContractExecutor struct {
	gitCommands      [][]string
	ghCommands       [][]string
	headRepository   string
	headOID          string
	localOID         string
	remoteFailure    bool
	defaultBranch    string
	occupied         bool
	occupyDuringPush bool
	malformed        bool
	pushURL          string
	fetchURL         string
	failCommand      string
}

func (executor *cleanupContractExecutor) ExecuteGit(_ context.Context, command execshell.CommandDetails) (execshell.ExecutionResult, error) {
	executor.gitCommands = append(executor.gitCommands, command.Arguments)
	arguments := strings.Join(command.Arguments, " ")
	if executor.failCommand != "" && strings.HasPrefix(arguments, executor.failCommand) {
		return execshell.ExecutionResult{}, fmt.Errorf("injected command failure")
	}
	switch {
	case strings.HasPrefix(arguments, "config --get remote."):
		return execshell.ExecutionResult{StandardOutput: "git@github.com:owner/selected.git\n"}, nil
	case strings.HasPrefix(arguments, "remote get-url --push") && executor.pushURL != "":
		return execshell.ExecutionResult{StandardOutput: executor.pushURL}, nil
	case strings.HasPrefix(arguments, "remote get-url") && executor.fetchURL != "":
		return execshell.ExecutionResult{StandardOutput: executor.fetchURL}, nil
	case strings.HasPrefix(arguments, "remote get-url"):
		return execshell.ExecutionResult{StandardOutput: "git@github.com:owner/selected.git\n"}, nil
	case strings.HasPrefix(arguments, "ls-remote --symref"):
		branch := executor.defaultBranch
		if branch == "" {
			branch = "main"
		}
		return execshell.ExecutionResult{StandardOutput: "ref: refs/heads/" + branch + "\tHEAD\n"}, nil
	case strings.HasPrefix(arguments, "ls-remote"):
		return execshell.ExecutionResult{StandardOutput: remoteCommitPlaceholderConstant + "\trefs/heads/feature/delete\n"}, nil
	case strings.HasPrefix(arguments, "for-each-ref"):
		record := cleanupLocalRecord(executor.localOID)
		if executor.occupied && record != "" {
			record = executor.localOID + "\x00/tmp/occupied\n"
		}
		return execshell.ExecutionResult{StandardOutput: record}, nil
	case strings.HasPrefix(arguments, "push") && executor.remoteFailure:
		return execshell.ExecutionResult{}, fmt.Errorf("remote rejected deletion")
	}
	if command.Arguments[0] == "push" && executor.occupyDuringPush {
		executor.occupied = true
	}
	return execshell.ExecutionResult{}, nil
}

func (executor *cleanupContractExecutor) ExecuteGitHubCLI(_ context.Context, command execshell.CommandDetails) (execshell.ExecutionResult, error) {
	executor.ghCommands = append(executor.ghCommands, command.Arguments)
	if executor.malformed {
		return execshell.ExecutionResult{StandardOutput: "{"}, nil
	}
	return execshell.ExecutionResult{StandardOutput: fmt.Sprintf(`[{"headRefName":"feature/delete","headRefOid":%q,"headRepository":{"nameWithOwner":%q}}]`, executor.headOID, executor.headRepository)}, nil
}

func TestCleanupProtectsBranchIdentityAndLocalWork(t *testing.T) {
	for _, scenario := range []struct {
		name             string
		headRepository   string
		headOID          string
		localOID         string
		remoteFailure    bool
		occupied         bool
		occupyDuringPush bool
		defaultBranch    string
		wantRemoteDelete bool
		wantLocalDelete  bool
	}{
		{name: "selected repository and exact tip", headRepository: "owner/selected", headOID: remoteCommitPlaceholderConstant, wantRemoteDelete: true},
		{name: "fork head preserved", headRepository: "fork/selected", headOID: remoteCommitPlaceholderConstant},
		{name: "reused branch preserved", headRepository: "owner/selected", headOID: strings.Repeat("2", 40)},
		{name: "unpublished local branch preserved", headRepository: "owner/selected", headOID: remoteCommitPlaceholderConstant, localOID: strings.Repeat("2", 40)},
		{name: "local reviewed branch removed", headRepository: "owner/selected", headOID: remoteCommitPlaceholderConstant, localOID: remoteCommitPlaceholderConstant, wantRemoteDelete: true, wantLocalDelete: true},
		{name: "checked-out branch preserved", headRepository: "owner/selected", headOID: remoteCommitPlaceholderConstant, localOID: remoteCommitPlaceholderConstant, occupied: true},
		{name: "checkout during push preserves local", headRepository: "owner/selected", headOID: remoteCommitPlaceholderConstant, localOID: remoteCommitPlaceholderConstant, occupyDuringPush: true, wantRemoteDelete: true},
		{name: "default branch preserved", headRepository: "owner/selected", headOID: remoteCommitPlaceholderConstant, defaultBranch: "feature/delete"},
		{name: "failed remote preserves local", headRepository: "owner/selected", headOID: remoteCommitPlaceholderConstant, localOID: remoteCommitPlaceholderConstant, remoteFailure: true, wantRemoteDelete: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			executor := &cleanupContractExecutor{headRepository: scenario.headRepository, headOID: scenario.headOID, localOID: scenario.localOID, remoteFailure: scenario.remoteFailure, occupied: scenario.occupied, occupyDuringPush: scenario.occupyDuringPush, defaultBranch: scenario.defaultBranch}
			service, err := branches.NewService(zap.NewNop(), executor, nil)
			require.NoError(t, err)
			_, err = service.Cleanup(context.Background(), branches.CleanupOptions{RemoteName: "upstream", PullRequestLimit: 10, WorkingDirectory: t.TempDir(), AssumeYes: true})
			require.NoError(t, err)
			require.Len(t, executor.ghCommands, 1)
			require.Contains(t, executor.ghCommands[0], "owner/selected")
			remoteDeleted, localDeleted := false, false
			for _, command := range executor.gitCommands {
				if command[0] == "push" {
					remoteDeleted = true
					require.Contains(t, command, "--force-with-lease=refs/heads/feature/delete:"+remoteCommitPlaceholderConstant)
				}
				if command[0] == "branch" || command[0] == "update-ref" {
					localDeleted = true
				}
			}
			require.Equal(t, scenario.wantRemoteDelete, remoteDeleted)
			require.Equal(t, scenario.wantLocalDelete, localDeleted)
		})
	}
}

func cleanupLocalRecord(oid string) string {
	if oid == "" {
		return ""
	}
	return oid + "\x00\n"
}

func TestCleanupRejectsDifferentPushRepository(t *testing.T) {
	executor := &cleanupContractExecutor{pushURL: "git@github.com:another/repository.git"}
	service, err := branches.NewService(zap.NewNop(), executor, nil)
	require.NoError(t, err)
	_, err = service.Cleanup(context.Background(), branches.CleanupOptions{RemoteName: "origin", PullRequestLimit: 10, WorkingDirectory: t.TempDir()})
	require.ErrorContains(t, err, "different fetch and push repositories")
	for _, command := range executor.gitCommands {
		require.NotEqual(t, "push", command[0])
	}
}

func TestCleanupUsesResolvedRemoteRepository(t *testing.T) {
	const resolved = "git@github.com:owner/rewritten.git"
	executor := &cleanupContractExecutor{
		fetchURL: resolved, pushURL: resolved,
		headRepository: "owner/selected", headOID: remoteCommitPlaceholderConstant,
	}
	service, err := branches.NewService(zap.NewNop(), executor, nil)
	require.NoError(t, err)
	_, err = service.Cleanup(context.Background(), branches.CleanupOptions{
		RemoteName: "origin", PullRequestLimit: 10, WorkingDirectory: t.TempDir(),
	})
	require.NoError(t, err)
	require.Len(t, executor.ghCommands, 1)
	require.Contains(t, executor.ghCommands[0], "owner/rewritten")
	for _, command := range executor.gitCommands {
		require.NotEqual(t, "push", command[0])
	}
}
