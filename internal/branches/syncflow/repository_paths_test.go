package syncflow

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tyemirov/gix/internal/execshell"
)

func TestSyncKeepsAdjacentRepositoryPathsDistinct(t *testing.T) {
	root := t.TempDir()
	first, adjacent := filepath.Join(root, "repository"), filepath.Join(root, "repository ")
	require.NoError(t, os.MkdirAll(first, 0o755))
	require.NoError(t, os.MkdirAll(adjacent, 0o755))
	require.False(t, sameFilesystemPath(first, adjacent))
	require.Equal(t, adjacent, normalizeFilesystemPath(adjacent))
	transaction := &strictSyncTransaction{}
	transaction.markWorktreeMutated(adjacent)
	require.True(t, transaction.worktreeMutated(adjacent))
	require.False(t, transaction.worktreeMutated(first))
}

func TestSyncWorktreeListingKeepsNULFramedPaths(t *testing.T) {
	path := filepath.Join(t.TempDir(), " checkout\nwith\ttabs ")
	output := "worktree " + path + "\x00HEAD " + strictSyncPreflightTestCommit + "\x00branch refs/heads/feature\x00locked operator reason\x00\x00"
	executor := &stubGitExecutor{responses: []stubGitResponse{{result: execshell.ExecutionResult{StandardOutput: output}}}}
	worktrees, err := listRepositoryWorktrees(context.Background(), executor, "/caller", "feature")
	require.NoError(t, err)
	require.Equal(t, []listedWorktree{{Path: path, Commit: strictSyncPreflightTestCommit, BranchName: "feature", Locked: true}}, worktrees)
	require.Equal(t, []string{"worktree", "list", "--porcelain", "-z"}, executor.recorded[0].Arguments)
}

func TestSyncAdministrativePathsKeepLiteralBytes(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"index ", " common\tdirectory ", "administrative\npath "} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(root, name)
			index, err := resolveStrictSyncIndexPath(root, path+"\n")
			require.NoError(t, err)
			require.Equal(t, path, index)
			executor := &stubGitExecutor{responses: []stubGitResponse{{result: execshell.ExecutionResult{StandardOutput: path + "\n"}}}}
			common, err := resolveStrictSyncCommonDirectory(context.Background(), executor, root)
			require.NoError(t, err)
			require.Equal(t, path, common)
			executor.responses = []stubGitResponse{{result: execshell.ExecutionResult{StandardOutput: path + "\n"}}}
			administrative, err := resolveStrictSyncAdministrativePath(context.Background(), executor, root, "MERGE_HEAD")
			require.NoError(t, err)
			require.Equal(t, path, administrative)
		})
	}
	gitDirectory := filepath.Join(root, "git-directory ")
	require.NoError(t, os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: "+gitDirectory+"\n"), 0o644))
	resolved, err := readStrictSyncGitDirectoryTarget(root)
	require.NoError(t, err)
	require.Equal(t, gitDirectory, resolved)
}

func TestMergeConflictPathsKeepLiteralBytes(t *testing.T) {
	root := t.TempDir()
	resolved, err := mergeConflictResolutionFilesystemPath(root, " notes/ plan.txt ")
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, " notes/ plan.txt "), resolved)
}

func TestMergeUnmergedPathsKeepNULFramedBytes(t *testing.T) {
	paths := []string{" notes.txt ", "line\nbreak.txt"}
	executor := &stubGitExecutor{responses: []stubGitResponse{{result: execshell.ExecutionResult{StandardOutput: paths[0] + "\x00" + paths[1] + "\x00"}}}}
	service := mergeConflictResolutionService{repositoryPath: t.TempDir(), executor: executor}
	actual, err := service.unmergedPaths(context.Background())
	require.NoError(t, err)
	require.Equal(t, paths, actual)
	require.Contains(t, executor.recorded[0].Arguments, "-z")
}

func TestChangeUsesLiteralRepositoryPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repository ")
	executor := &stubGitExecutor{responses: []stubGitResponse{{result: execshell.ExecutionResult{StandardOutput: "origin\n"}}}}
	service, err := NewService(ServiceDependencies{GitExecutor: executor})
	require.NoError(t, err)
	result, err := service.Change(context.Background(), Options{RepositoryPath: path, BranchName: " feature "})
	require.NoError(t, err)
	require.Equal(t, path, result.RepositoryPath)
	require.Equal(t, "feature", result.BranchName)
	for _, command := range executor.recorded {
		require.Equal(t, path, command.WorkingDirectory)
	}
}
