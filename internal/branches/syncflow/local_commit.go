package syncflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tyemirov/gix/internal/commitmsg"
	"github.com/tyemirov/gix/internal/repos/shared"
	"github.com/tyemirov/utils/llm"
)

// CommitPendingWork commits the repository's pending changes from a private
// index prepared before the model request. It publishes the index only after
// a successful commit against the original checkout and index.
func CommitPendingWork(ctx context.Context, executor shared.GitExecutor, repositoryPath string, client llm.ChatClient, maxTokens int) (message string, returnedErr error) {
	if err := ensureWorktreeHasNoOperatorOwnedGitOperation(ctx, executor, repositoryPath); err != nil {
		return "", err
	}
	if err := ensureWorktreeHasNoOperatorOwnedUnmergedIndex(ctx, executor, repositoryPath); err != nil {
		return "", err
	}
	checkpoint, checkpointErr := captureStrictSyncDirtyClusterCheckpoint(ctx, executor, repositoryPath)
	if checkpointErr != nil {
		return "", checkpointErr
	}
	privateIndex, createErr := os.CreateTemp(filepath.Dir(checkpoint.IndexPath), "gix-commit-index-*")
	if createErr != nil {
		return "", fmt.Errorf("create private index for %s: %w", repositoryPath, createErr)
	}
	privatePath := privateIndex.Name()
	preservePrivateIndex := false
	defer func() {
		if preservePrivateIndex {
			return
		}
		if err := os.Remove(privatePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			returnedErr = errors.Join(returnedErr, fmt.Errorf("remove private index for %s: %w", repositoryPath, err))
		}
	}()
	if err := copyStrictSyncIndex(checkpoint.IndexPath, privateIndex); err != nil {
		return "", err
	}
	privateExecutor := strictSyncIndexExecutor{GitExecutor: executor, indexPath: privatePath}
	if err := executeGit(ctx, privateExecutor, repositoryPath, []string{gitAddSubcommandConstant, gitAddAllFlagConstant}); err != nil {
		return "", fmt.Errorf("stage pending work in %s: %w", repositoryPath, err)
	}
	if err := validateStrictSyncDirtyClusterCheckpoint(ctx, executor, repositoryPath, ".", checkpoint); err != nil {
		return "", err
	}

	generator := commitmsg.Generator{GitExecutor: privateExecutor, Client: client}
	result, generateErr := generator.Generate(ctx, commitmsg.Options{
		RepositoryPath: repositoryPath, Source: commitmsg.DiffSourceStaged, MaxTokens: maxTokens,
	})
	if generateErr != nil {
		return "", fmt.Errorf("generate commit message for %s: %w", repositoryPath, generateErr)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	lock, lockErr := acquireStrictSyncIndexLock(checkpoint.IndexPath)
	if lockErr != nil {
		return "", fmt.Errorf(strictSyncDirtyClusterLockTemplate, checkpoint.IndexPath, lockErr)
	}
	defer func() {
		if err := lock.release(); err != nil {
			returnedErr = errors.Join(returnedErr, fmt.Errorf(strictSyncDirtyClusterUnlockTemplate, lock.lockPath, err))
		}
	}()
	if err := validateStrictSyncDirtyClusterCheckpoint(ctx, executor, repositoryPath, ".", checkpoint); err != nil {
		return "", err
	}
	if err := executeGit(ctx, privateExecutor, repositoryPath, []string{gitCommitSubcommandConstant, gitCommitMessageFlagConstant, result.Message}); err != nil {
		if stateErr := validateStrictSyncDirtyClusterCheckpoint(ctx, executor, repositoryPath, ".", checkpoint); stateErr != nil {
			preservePrivateIndex = true
			return "", fmt.Errorf("commit in %s returned failure with changed or unknown checkout state; private index retained at %s: %w", repositoryPath, privatePath, errors.Join(err, stateErr))
		}
		return "", fmt.Errorf("commit pending work in %s: %w", repositoryPath, err)
	}
	if err := os.Rename(privatePath, checkpoint.IndexPath); err != nil {
		preservePrivateIndex = true
		return result.Message, fmt.Errorf("commit created in %s; index publication failed and private index was retained at %s: %w", repositoryPath, privatePath, err)
	}
	return result.Message, nil
}
