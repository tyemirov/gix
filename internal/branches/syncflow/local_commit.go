package syncflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tyemirov/gix/internal/commitmsg"
	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/repos/shared"
	"github.com/tyemirov/utils/llm"
)

const (
	gitSymbolicRefSubcommandConstant    = "symbolic-ref"
	gitSymbolicRefNoRecurseFlagConstant = "--no-recurse"
	gitSymbolicRefDetachedExitCode      = 1
	localCommitRefFormat                = "--format=%(refname)%00%(objectname)%00%(objecttype)"
)

type localCommitCheckout struct {
	SymbolicRef string
	TargetRef   string
	CommitID    string
}

type localCommitCheckpoint struct {
	Checkout     localCommitCheckout
	IndexPath    string
	IndexPresent bool
	Index        strictSyncSemanticIndex
}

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
	checkpoint, checkpointErr := captureLocalCommitCheckpoint(ctx, executor, repositoryPath)
	if checkpointErr != nil {
		return "", checkpointErr
	}
	privateDirectory, createErr := os.MkdirTemp(filepath.Dir(checkpoint.IndexPath), "gix-commit-index-*")
	if createErr != nil {
		return "", fmt.Errorf("create private index for %s: %w", repositoryPath, createErr)
	}
	preservePrivateIndex := false
	defer func() {
		if preservePrivateIndex {
			return
		}
		if err := os.RemoveAll(privateDirectory); err != nil {
			returnedErr = errors.Join(returnedErr, fmt.Errorf("remove private index for %s: %w", repositoryPath, err))
		}
	}()

	// Git initializes an absent index when it stages the first changes.
	privatePath := filepath.Join(privateDirectory, gitIndexPathNameConstant)
	if checkpoint.IndexPresent {
		privateIndex, createErr := os.CreateTemp(privateDirectory, gitIndexPathNameConstant+"-*")
		if createErr != nil {
			return "", fmt.Errorf("create private index file for %s: %w", repositoryPath, createErr)
		}
		privatePath = privateIndex.Name()
		if err := copyStrictSyncIndex(checkpoint.IndexPath, privateIndex); err != nil {
			return "", err
		}
	}
	privateExecutor := strictSyncIndexExecutor{GitExecutor: executor, indexPath: privatePath}
	if err := executeGit(ctx, privateExecutor, repositoryPath, []string{gitAddSubcommandConstant, gitAddAllFlagConstant}); err != nil {
		return "", fmt.Errorf("stage pending work in %s: %w", repositoryPath, err)
	}
	if err := validateLocalCommitCheckpoint(ctx, executor, repositoryPath, checkpoint); err != nil {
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
	if err := validateLocalCommitCheckpoint(ctx, executor, repositoryPath, checkpoint); err != nil {
		return "", err
	}
	if err := executeGit(ctx, privateExecutor, repositoryPath, []string{gitCommitSubcommandConstant, gitCommitMessageFlagConstant, result.Message}); err != nil {
		if stateErr := validateLocalCommitCheckpoint(ctx, executor, repositoryPath, checkpoint); stateErr != nil {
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

func captureLocalCommitCheckpoint(ctx context.Context, executor shared.GitExecutor, repositoryPath string) (localCommitCheckpoint, error) {
	checkout, err := captureLocalCommitCheckout(ctx, executor, repositoryPath)
	if err != nil {
		return localCommitCheckpoint{}, fmt.Errorf("capture pending commit checkout at %s: %w", repositoryPath, err)
	}
	indexPath, err := resolveCheckoutIndexPath(ctx, executor, repositoryPath)
	if err != nil {
		return localCommitCheckpoint{}, fmt.Errorf("resolve pending commit index for %s: %w", repositoryPath, err)
	}

	checkpoint := localCommitCheckpoint{Checkout: checkout, IndexPath: indexPath}
	if _, err := os.Lstat(indexPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return checkpoint, nil
		}
		return localCommitCheckpoint{}, fmt.Errorf("inspect pending commit index %s: %w", indexPath, err)
	}
	index, err := captureStrictSyncSemanticIndex(ctx, executor, repositoryPath)
	if err != nil {
		return localCommitCheckpoint{}, err
	}
	checkpoint.IndexPresent = true
	checkpoint.Index = index
	return checkpoint, nil
}

func captureLocalCommitCheckout(ctx context.Context, executor shared.GitExecutor, repositoryPath string) (localCommitCheckout, error) {
	symbolicResult, err := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{gitSymbolicRefSubcommandConstant, gitRevParseQuietFlagConstant, gitSymbolicRefNoRecurseFlagConstant, gitHeadReferenceConstant},
		WorkingDirectory: repositoryPath,
	})
	if err != nil {
		var commandFailure execshell.CommandFailedError
		if !errors.As(err, &commandFailure) || commandFailure.Result.ExitCode != gitSymbolicRefDetachedExitCode {
			return localCommitCheckout{}, err
		}
		result, detachedErr := executor.ExecuteGit(ctx, execshell.CommandDetails{
			Arguments:        []string{gitRevParseSubcommandConstant, gitVerifyFlagConstant, gitEndOfOptionsFlagConstant, gitHeadReferenceConstant + gitCommitPeelSuffixConstant},
			WorkingDirectory: repositoryPath,
		})
		if detachedErr != nil {
			return localCommitCheckout{}, detachedErr
		}
		return localCommitCheckout{CommitID: strings.TrimSpace(result.StandardOutput)}, nil
	}

	reference := strings.TrimSuffix(symbolicResult.StandardOutput, "\n")
	targetResult, err := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{gitSymbolicRefSubcommandConstant, gitHeadReferenceConstant},
		WorkingDirectory: repositoryPath,
	})
	if err != nil {
		return localCommitCheckout{}, fmt.Errorf("resolve symbolic HEAD target from %q: %w", reference, err)
	}
	target := strings.TrimSuffix(targetResult.StandardOutput, "\n")
	tip, err := resolveLocalCommitSymbolicTip(ctx, executor, repositoryPath, target)
	if err != nil {
		return localCommitCheckout{}, err
	}
	return localCommitCheckout{
		SymbolicRef: reference,
		TargetRef:   target,
		CommitID:    tip,
	}, nil
}

func resolveLocalCommitSymbolicTip(ctx context.Context, executor shared.GitExecutor, repositoryPath string, reference string) (string, error) {
	// A successful listing can show an absent ref without treating a command
	// failure as an unborn branch. The exact name sorts before its descendants.
	result, err := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{gitForEachRefSubcommandConstant, "--count=1", localCommitRefFormat, gitPathspecSeparatorConstant, reference},
		WorkingDirectory: repositoryPath,
	})
	if err != nil {
		return "", fmt.Errorf("read symbolic HEAD target %q: %w", reference, err)
	}
	if diagnostic := strings.TrimSpace(result.StandardError); diagnostic != "" {
		return "", fmt.Errorf("read symbolic HEAD target %q: %s", reference, diagnostic)
	}
	fields := strings.Split(strings.TrimSuffix(result.StandardOutput, "\n"), "\x00")
	if fields[0] != reference {
		if strings.HasPrefix(reference, gitLocalHeadsPrefixConstant) {
			return "", nil
		}
		return "", fmt.Errorf("symbolic HEAD target %q is missing", reference)
	}
	if len(fields) != 3 || fields[2] != gitCommitSubcommandConstant {
		return "", fmt.Errorf("symbolic HEAD target %q does not resolve to a commit", reference)
	}
	return fields[1], nil
}

func validateLocalCommitCheckpoint(ctx context.Context, executor shared.GitExecutor, repositoryPath string, expected localCommitCheckpoint) error {
	inspectionContext, cancelInspection := context.WithTimeout(context.WithoutCancel(ctx), mergeConflictResolutionRollbackTimeout)
	defer cancelInspection()

	actual, err := captureLocalCommitCheckpoint(inspectionContext, executor, repositoryPath)
	if err != nil {
		return fmt.Errorf("recheck pending commit ownership at %s: %w", repositoryPath, err)
	}
	var changes []string
	if actual.Checkout != expected.Checkout {
		changes = append(changes, fmt.Sprintf("checkout changed from %s to %s", expected.Checkout.describe(), actual.Checkout.describe()))
	}
	if actual.IndexPath != expected.IndexPath || actual.IndexPresent != expected.IndexPresent || actual.Index != expected.Index {
		changes = append(changes, "index changed")
	}
	if len(changes) > 0 {
		return fmt.Errorf("worktree %s changed outside the pending commit: %s", repositoryPath, strings.Join(changes, "; "))
	}
	return nil
}

func (checkout localCommitCheckout) describe() string {
	if checkout.SymbolicRef == "" {
		return "detached HEAD at " + checkout.CommitID
	}
	reference := checkout.SymbolicRef
	if checkout.SymbolicRef != checkout.TargetRef {
		reference += " targeting " + checkout.TargetRef
	}
	if checkout.CommitID == "" {
		return "unborn " + reference
	}
	return reference + " at " + checkout.CommitID
}
