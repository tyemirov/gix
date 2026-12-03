package branches_test

import (
	"context"
	"fmt"
	"path/filepath"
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
	headBranch       string
	otherRemoteHeads string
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
		return execshell.ExecutionResult{StandardOutput: executor.otherRemoteHeads + fmt.Sprintf(remoteBranchOutputTemplateConstant, remoteCommitPlaceholderConstant, executor.reviewedBranch())}, nil
	case strings.HasPrefix(arguments, "for-each-ref"):
		if executor.localOID == "" {
			return execshell.ExecutionResult{}, nil
		}
		worktreePath := ""
		if executor.occupied {
			worktreePath = "/tmp/occupied\n \t"
		}
		return execshell.ExecutionResult{StandardOutput: fmt.Sprintf("refs/heads/%s\x00%s\x00%s\n", executor.reviewedBranch(), executor.localOID, worktreePath)}, nil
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
	return execshell.ExecutionResult{StandardOutput: fmt.Sprintf(`[{"headRefName":%q,"headRefOid":%q,"headRepository":{"nameWithOwner":%q}}]`, executor.reviewedBranch(), executor.headOID, executor.headRepository)}, nil
}

func (executor *cleanupContractExecutor) reviewedBranch() string {
	if executor.headBranch == "" {
		return "feature/delete"
	}
	return executor.headBranch
}

type cleanupLocalGitExecutor struct {
	*cleanupContractExecutor
	local         *execshell.ShellExecutor
	allowFilePush bool
}

func (executor cleanupLocalGitExecutor) ExecuteGit(ctx context.Context, command execshell.CommandDetails) (execshell.ExecutionResult, error) {
	if command.Arguments[0] == "for-each-ref" || command.Arguments[0] == "branch" {
		return executor.local.ExecuteGit(ctx, command)
	}
	if command.Arguments[0] == "push" && executor.allowFilePush {
		executor.gitCommands = append(executor.gitCommands, command.Arguments)
		return executor.local.ExecuteGit(ctx, command)
	}
	return executor.cleanupContractExecutor.ExecuteGit(ctx, command)
}

func newCleanupLocalGit(t *testing.T) (*execshell.ShellExecutor, func(string, ...string) string) {
	t.Helper()
	local, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
	require.NoError(t, err)
	runGit := func(directory string, arguments ...string) string {
		t.Helper()
		result, err := local.ExecuteGit(t.Context(), execshell.CommandDetails{WorkingDirectory: directory, Arguments: arguments})
		require.NoError(t, err)
		return result.StandardOutput
	}
	return local, runGit
}

func TestCleanupIgnoresCheckedOutLocalBranchWithMatchingPrefix(t *testing.T) {
	root := t.TempDir()
	repository := filepath.Join(root, "work\nspace \t")
	local, runGit := newCleanupLocalGit(t)
	runGit(root, "init", "--initial-branch=main", repository)
	runGit(repository, "-c", "user.name=Test User", "-c", "user.email=test@example.com", "-c", "commit.gpgSign=false", "commit", "--allow-empty", "-m", "initial")
	runGit(repository, "switch", "-c", "feature/experiment")
	executor := cleanupLocalGitExecutor{
		cleanupContractExecutor: &cleanupContractExecutor{headBranch: "feature", headRepository: "owner/selected", headOID: remoteCommitPlaceholderConstant},
		local:                   local,
	}
	service, err := branches.NewService(zap.NewNop(), executor, nil)
	require.NoError(t, err)
	summary, err := service.Cleanup(t.Context(), branches.CleanupOptions{RemoteName: "origin", PullRequestLimit: 10, WorkingDirectory: repository, AssumeYes: true})
	require.NoError(t, err)
	require.Equal(t, branches.CleanupSummary{ClosedBranches: 1, DeletedBranches: 1}, summary)
	require.Contains(t, executor.gitCommands, []string{"push", "--force-with-lease=refs/heads/feature:" + remoteCommitPlaceholderConstant, "origin", "--delete", "refs/heads/feature"})
	require.Equal(t, "refs/heads/feature/experiment\n", runGit(repository, "symbolic-ref", "HEAD"))
}

func TestCleanupPreservesSameNamedTagWhenRemoteBranchDisappears(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	root := t.TempDir()
	repository := filepath.Join(root, "repository")
	remote := filepath.Join(root, "remote.git")
	local, runGit := newCleanupLocalGit(t)
	runGit(root, "init", "--bare", remote)
	runGit(root, "init", "--initial-branch=main", repository)
	runGit(repository, "-c", "user.name=Test User", "-c", "user.email=test@example.com", "-c", "commit.gpgSign=false", "commit", "--allow-empty", "-m", "initial")
	runGit(repository, "tag", "review")
	runGit(repository, "remote", "add", "origin", remote)
	runGit(repository, "push", "origin", "refs/tags/review")
	before := runGit(remote, "rev-parse", "refs/tags/review")
	executor := cleanupLocalGitExecutor{
		cleanupContractExecutor: &cleanupContractExecutor{headBranch: "review", headRepository: "owner/selected", headOID: remoteCommitPlaceholderConstant},
		local:                   local,
		allowFilePush:           true,
	}
	service, err := branches.NewService(zap.NewNop(), executor, nil)
	require.NoError(t, err)
	summary, err := service.Cleanup(t.Context(), branches.CleanupOptions{RemoteName: "origin", PullRequestLimit: 10, WorkingDirectory: repository, AssumeYes: true})
	require.NoError(t, err)
	require.Equal(t, before, runGit(remote, "for-each-ref", "--format=%(objectname)", "refs/tags/review"))
	require.Equal(t, 0, summary.DeletedBranches)
	require.Equal(t, 1, summary.FailedBranches)
}

func TestCleanupPreservesLiteralUnicodeBranchIdentity(t *testing.T) {
	const literalBranch = "feature\u00a0"
	for _, scenario := range []struct {
		name          string
		defaultBranch string
		wantSummary   branches.CleanupSummary
	}{
		{name: "similar default", defaultBranch: "feature", wantSummary: branches.CleanupSummary{ClosedBranches: 1, DeletedBranches: 1}},
		{name: "exact default", defaultBranch: literalBranch},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			executor := &cleanupContractExecutor{
				headBranch: literalBranch, headRepository: "owner/selected", headOID: remoteCommitPlaceholderConstant,
				otherRemoteHeads: fmt.Sprintf(remoteBranchOutputTemplateConstant, strings.Repeat("2", 40), "feature"),
				defaultBranch:    scenario.defaultBranch,
			}
			service, err := branches.NewService(zap.NewNop(), executor, nil)
			require.NoError(t, err)
			summary, err := service.Cleanup(t.Context(), branches.CleanupOptions{RemoteName: "origin", PullRequestLimit: 10, WorkingDirectory: t.TempDir(), AssumeYes: true})
			require.NoError(t, err)
			require.Equal(t, scenario.wantSummary, summary)
		})
	}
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
					require.Equal(t, "refs/heads/feature/delete", command[len(command)-1])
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
