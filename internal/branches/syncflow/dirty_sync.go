package syncflow

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tyemirov/gix/internal/commitmsg"
	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/repos/shared"
	"github.com/tyemirov/gix/internal/repos/worktree"
	"github.com/tyemirov/gix/internal/workflow"
)

const (
	gitPathspecSeparatorConstant          = "--"
	gitLiteralPathspecsEnvironment        = "GIT_LITERAL_PATHSPECS"
	strictSyncConflictWorktreeMessage     = "worktree has unresolved conflicts; resolve them before syncing"
	strictSyncDirtyCommitFailureTemplate  = "failed to save dirty work before syncing: %w"
	strictSyncDirtyStageFailureTemplate   = "failed to stage dirty sync cluster %q: %w"
	strictSyncDirtyMessageFailureTemplate = "failed to generate dirty sync commit message for %q: %w"
	strictSyncDirtyClusterFailureTemplate = "failed to commit dirty sync cluster %q: %w"
	strictSyncGeneratedBranchPrefix       = "gix"
	strictSyncGeneratedSemanticFallback   = "work"
	strictSyncGeneratedSemanticSlugLimit  = 56
	strictSyncGeneratedBranchFailure      = "failed to generate dirty sync branch name: %w"
	strictSyncGeneratedBranchLimit        = 100
	strictSyncGeneratedBranchLimitMessage = "unable to select generated sync branch after 100 attempts for %q"
	strictSyncDirtyClusterStateTemplate   = "worktree %s changed outside the strict-sync transaction while generating the commit message for dirty cluster %q: %s"
	strictSyncDirtyClusterCaptureTemplate = "capture dirty sync cluster ownership at %s: %w"
	strictSyncDirtyClusterLockTemplate    = "lock dirty sync cluster index at %s: %w"
	strictSyncDirtyClusterCopyTemplate    = "copy dirty sync cluster index from %s: %w"
	strictSyncDirtyClusterUnlockTemplate  = "release dirty sync cluster index lock at %s: %w"
	gitDiffNoRenamesFlagConstant          = "--no-renames"
	gitDiffRawFlagConstant                = "--raw"
	gitDiffNoAbbrevFlagConstant           = "--no-abbrev"
	gitDiffITAInvisibleFlagConstant       = "--ita-invisible-in-index"
	gitNullOutputFlagConstant             = "-z"
	gitLsFilesStageFlagConstant           = "--stage"
	gitLsFilesAssumeUnchangedFlagConstant = "-v"
	gitLsFilesResolveUndoFlagConstant     = "--resolve-undo"
	gitIndexFileEnvironmentNameConstant   = "GIT_INDEX_FILE"
	gitIndexPathNameConstant              = "index"
	gitIndexLockSuffixConstant            = ".lock"
)

var syncConventionalCommitTypes = map[string]struct{}{
	"build":    {},
	"chore":    {},
	"ci":       {},
	"docs":     {},
	"feat":     {},
	"fix":      {},
	"perf":     {},
	"refactor": {},
	"revert":   {},
	"style":    {},
	"test":     {},
}

type syncCommitCluster struct {
	Root           string
	TrackedPaths   []string
	UntrackedPaths []string
}

type strictSyncDirtyClusterCheckpoint struct {
	BranchName string
	CommitID   string
	IndexPath  string
	Index      strictSyncSemanticIndex
}

type strictSyncSemanticIndex struct {
	Entries         string
	IntentToAddDiff string
	ResolveUndo     string
}

type strictSyncDirtyClusterCommitExecutor interface {
	commitStrictSyncDirtyCluster(context.Context, string, string, string, strictSyncDirtyClusterCheckpoint) error
}

type strictSyncIndexLock struct {
	indexPath string
	lockPath  string
	file      *os.File
}

type strictSyncDirtyBranchStartPoint uint8

const (
	strictSyncDirtyBranchStartCurrentCheckout strictSyncDirtyBranchStartPoint = iota
	strictSyncDirtyBranchStartRemoteBase
)

func saveDirtyWorkClusters(ctx context.Context, executor shared.GitExecutor, repositoryPath string, statusEntries []string, options worktreeAdoptionCommitMessageOptions) (int, error) {
	clusters := buildSyncCommitClusters(statusEntries)
	if len(clusters) == 0 {
		return 0, nil
	}
	client, clientErr := resolveCommitMessageClient(options)
	if clientErr != nil {
		return 0, clientErr
	}

	generator := commitmsg.Generator{
		GitExecutor: executor,
		Client:      client,
	}

	committedClusters := 0
	for clusterIndex := range clusters {
		cluster := clusters[clusterIndex]
		checkpoint, changed, prepareErr := prepareStrictSyncDirtyCluster(ctx, executor, repositoryPath, cluster)
		if prepareErr != nil {
			return committedClusters, prepareErr
		}
		if !changed {
			continue
		}
		result, generateErr := generator.Generate(ctx, commitmsg.Options{
			RepositoryPath: repositoryPath,
			Source:         commitmsg.DiffSourceStaged,
			MaxTokens:      options.MaxTokens,
		})
		if generateErr != nil {
			if ownershipErr := validateStrictSyncDirtyClusterCheckpoint(ctx, executor, repositoryPath, cluster.Root, checkpoint); ownershipErr != nil {
				return committedClusters, ownershipErr
			}
			return committedClusters, fmt.Errorf(strictSyncDirtyMessageFailureTemplate, cluster.Root, generateErr)
		}
		if commitErr := commitStrictSyncDirtyCluster(ctx, executor, repositoryPath, cluster.Root, result.Message, checkpoint); commitErr != nil {
			return committedClusters, fmt.Errorf(strictSyncDirtyClusterFailureTemplate, cluster.Root, commitErr)
		}
		committedClusters++
	}

	return committedClusters, nil
}

// The test seam supplies an in-memory index; production always uses the locked
// on-disk index preparation below.
type strictSyncDirtyClusterPreparer interface {
	prepareStrictSyncDirtyCluster(context.Context, string, syncCommitCluster) (strictSyncDirtyClusterCheckpoint, bool, error)
}

type strictSyncIndexExecutor struct {
	shared.GitExecutor
	indexPath string
}

func (executor strictSyncIndexExecutor) ExecuteGit(ctx context.Context, details execshell.CommandDetails) (execshell.ExecutionResult, error) {
	environment := make(map[string]string, len(details.EnvironmentVariables)+1)
	for name, value := range details.EnvironmentVariables {
		environment[name] = value
	}
	environment[gitIndexFileEnvironmentNameConstant] = executor.indexPath
	details.EnvironmentVariables = environment
	return executor.GitExecutor.ExecuteGit(ctx, details)
}

func prepareStrictSyncDirtyCluster(ctx context.Context, executor shared.GitExecutor, repositoryPath string, cluster syncCommitCluster) (checkpoint strictSyncDirtyClusterCheckpoint, changed bool, resultErr error) {
	if preparer, ok := executor.(strictSyncDirtyClusterPreparer); ok {
		return preparer.prepareStrictSyncDirtyCluster(ctx, repositoryPath, cluster)
	}
	initial, captureErr := captureStrictSyncDirtyClusterCheckpoint(ctx, executor, repositoryPath)
	if captureErr != nil {
		return checkpoint, false, captureErr
	}
	indexLock, lockErr := acquireStrictSyncIndexLock(initial.IndexPath)
	if lockErr != nil {
		ownershipErr := fmt.Errorf(strictSyncDirtyClusterLockTemplate, initial.IndexPath, lockErr)
		return checkpoint, false, markStrictSyncOwnershipLost(ctx, ownershipErr)
	}
	defer func() {
		if releaseErr := indexLock.release(); releaseErr != nil {
			resultErr = errors.Join(resultErr, releaseErr)
		}
	}()
	if ownershipErr := validateStrictSyncDirtyClusterCheckpoint(ctx, executor, repositoryPath, cluster.Root, initial); ownershipErr != nil {
		return checkpoint, false, ownershipErr
	}
	if copyErr := indexLock.copyIndex(); copyErr != nil {
		return checkpoint, false, copyErr
	}
	privateExecutor := strictSyncIndexExecutor{GitExecutor: executor, indexPath: indexLock.lockPath}
	if stageErr := stageStrictSyncDirtyCluster(ctx, privateExecutor, repositoryPath, cluster); stageErr != nil {
		if ownershipErr := validateStrictSyncDirtyClusterCheckpoint(ctx, executor, repositoryPath, cluster.Root, initial); ownershipErr != nil {
			return checkpoint, false, ownershipErr
		}
		return checkpoint, false, stageErr
	}
	// This expectation comes from our private index while ordinary writers are
	// excluded. It is never reconstructed from the live index after publication.
	intended, intendedErr := captureStrictSyncSemanticIndex(ctx, privateExecutor, repositoryPath)
	if intendedErr != nil {
		return checkpoint, false, intendedErr
	}
	if ownershipErr := validateStrictSyncDirtyClusterCheckpoint(ctx, executor, repositoryPath, cluster.Root, initial); ownershipErr != nil {
		return checkpoint, false, ownershipErr
	}
	checkpoint = initial
	checkpoint.Index = intended
	if publishErr := os.Rename(indexLock.lockPath, indexLock.indexPath); publishErr != nil {
		return checkpoint, false, fmt.Errorf(strictSyncDirtyStageFailureTemplate, cluster.Root, publishErr)
	}
	// Rename releases this lock. Do not remove a later writer's lock on return.
	indexLock.lockPath = ""
	if ownershipErr := validateStrictSyncDirtyClusterCheckpoint(ctx, executor, repositoryPath, cluster.Root, checkpoint); ownershipErr != nil {
		return checkpoint, false, ownershipErr
	}
	return checkpoint, intended.IntentToAddDiff != "", nil
}

func stageStrictSyncDirtyCluster(ctx context.Context, executor shared.GitExecutor, repositoryPath string, cluster syncCommitCluster) error {
	if resetErr := executeGit(ctx, executor, repositoryPath, []string{gitResetSubcommandConstant}); resetErr != nil {
		return resetErr
	}
	if len(cluster.TrackedPaths) > 0 {
		trackedStageArguments := []string{gitAddSubcommandConstant, gitAddForceFlagConstant, gitAddAllFlagConstant, gitPathspecSeparatorConstant}
		trackedStageArguments = append(trackedStageArguments, cluster.TrackedPaths...)
		if stageErr := stageStrictSyncLiteralPaths(ctx, executor, repositoryPath, trackedStageArguments); stageErr != nil {
			return fmt.Errorf(strictSyncDirtyStageFailureTemplate, cluster.Root, stageErr)
		}
	}
	if len(cluster.UntrackedPaths) > 0 {
		untrackedStageArguments := []string{gitAddSubcommandConstant, gitAddAllFlagConstant, gitPathspecSeparatorConstant}
		untrackedStageArguments = append(untrackedStageArguments, cluster.UntrackedPaths...)
		if stageErr := stageStrictSyncLiteralPaths(ctx, executor, repositoryPath, untrackedStageArguments); stageErr != nil {
			return fmt.Errorf(strictSyncDirtyStageFailureTemplate, cluster.Root, stageErr)
		}
	}
	return nil
}

func stageStrictSyncLiteralPaths(ctx context.Context, executor shared.GitExecutor, repositoryPath string, arguments []string) error {
	return executeGitDetails(ctx, executor, execshell.CommandDetails{
		Arguments:            arguments,
		WorkingDirectory:     repositoryPath,
		EnvironmentVariables: map[string]string{gitLiteralPathspecsEnvironment: "1"},
	})
}

func captureStrictSyncDirtyClusterCheckpoint(ctx context.Context, executor shared.GitExecutor, repositoryPath string) (strictSyncDirtyClusterCheckpoint, error) {
	indexPath, indexPathErr := resolveCheckoutIndexPath(ctx, executor, repositoryPath)
	if indexPathErr != nil {
		return strictSyncDirtyClusterCheckpoint{}, fmt.Errorf(strictSyncDirtyClusterCaptureTemplate, repositoryPath, indexPathErr)
	}
	index, indexErr := captureStrictSyncSemanticIndex(ctx, executor, repositoryPath)
	if indexErr != nil {
		return strictSyncDirtyClusterCheckpoint{}, indexErr
	}
	branchResult, branchErr := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{gitRevParseSubcommandConstant, gitAbbrevRefFlagConstant, gitHeadReferenceConstant},
		WorkingDirectory: repositoryPath,
	})
	if branchErr != nil {
		return strictSyncDirtyClusterCheckpoint{}, fmt.Errorf(strictSyncDirtyClusterCaptureTemplate, repositoryPath, branchErr)
	}
	commitResult, commitErr := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{gitRevParseSubcommandConstant, gitVerifyFlagConstant, gitHeadReferenceConstant},
		WorkingDirectory: repositoryPath,
	})
	if commitErr != nil {
		return strictSyncDirtyClusterCheckpoint{}, fmt.Errorf(strictSyncDirtyClusterCaptureTemplate, repositoryPath, commitErr)
	}
	return strictSyncDirtyClusterCheckpoint{
		BranchName: strings.TrimSpace(branchResult.StandardOutput),
		CommitID:   strings.TrimSpace(commitResult.StandardOutput),
		IndexPath:  indexPath,
		Index:      index,
	}, nil
}

func validateStrictSyncDirtyClusterCheckpoint(ctx context.Context, executor shared.GitExecutor, repositoryPath string, clusterRoot string, expected strictSyncDirtyClusterCheckpoint) error {
	inspectionContext, cancelInspection := context.WithTimeout(context.WithoutCancel(ctx), mergeConflictResolutionRollbackTimeout)
	defer cancelInspection()

	actual, checkpointErr := captureStrictSyncDirtyClusterCheckpoint(inspectionContext, executor, repositoryPath)
	if checkpointErr != nil {
		ownershipErr := fmt.Errorf(
			strictSyncDirtyClusterStateTemplate,
			repositoryPath,
			clusterRoot,
			fmt.Sprintf("current checkout and index could not be inspected: %s", strings.TrimSpace(checkpointErr.Error())),
		)
		return markStrictSyncOwnershipLost(ctx, ownershipErr)
	}

	changes := make([]string, 0, 2)
	if actual.BranchName != expected.BranchName || actual.CommitID != expected.CommitID {
		changes = append(changes, fmt.Sprintf(
			"checkout changed from %s at %s to %s at %s",
			strictSyncCheckoutName(expected.BranchName),
			expected.CommitID,
			strictSyncCheckoutName(actual.BranchName),
			actual.CommitID,
		))
	}
	if actual.IndexPath != expected.IndexPath || actual.Index != expected.Index {
		changes = append(changes, "index changed")
	}
	if len(changes) == 0 {
		return nil
	}
	ownershipErr := fmt.Errorf(
		strictSyncDirtyClusterStateTemplate,
		repositoryPath,
		clusterRoot,
		strings.Join(changes, "; "),
	)
	return markStrictSyncOwnershipLost(ctx, ownershipErr)
}

func captureStrictSyncSemanticIndex(ctx context.Context, executor shared.GitExecutor, repositoryPath string) (strictSyncSemanticIndex, error) {
	entriesResult, entriesErr := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments: []string{
			gitLsFilesSubcommandConstant,
			gitLsFilesStageFlagConstant,
			gitLsFilesAssumeUnchangedFlagConstant,
			gitNullOutputFlagConstant,
		},
		WorkingDirectory: repositoryPath,
	})
	if entriesErr != nil {
		return strictSyncSemanticIndex{}, fmt.Errorf(strictSyncDirtyClusterCaptureTemplate, repositoryPath, entriesErr)
	}
	intentToAddResult, intentToAddErr := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments: []string{
			gitDiffSubcommandConstant,
			gitDiffCachedFlagConstant,
			gitDiffRawFlagConstant,
			gitDiffNoAbbrevFlagConstant,
			gitDiffNoRenamesFlagConstant,
			gitDiffITAInvisibleFlagConstant,
			gitNullOutputFlagConstant,
			gitPathspecSeparatorConstant,
		},
		WorkingDirectory: repositoryPath,
	})
	if intentToAddErr != nil {
		return strictSyncSemanticIndex{}, fmt.Errorf(strictSyncDirtyClusterCaptureTemplate, repositoryPath, intentToAddErr)
	}
	resolveUndoResult, resolveUndoErr := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments: []string{
			gitLsFilesSubcommandConstant,
			gitLsFilesResolveUndoFlagConstant,
			gitNullOutputFlagConstant,
		},
		WorkingDirectory: repositoryPath,
	})
	if resolveUndoErr != nil {
		return strictSyncSemanticIndex{}, fmt.Errorf(strictSyncDirtyClusterCaptureTemplate, repositoryPath, resolveUndoErr)
	}
	return strictSyncSemanticIndex{
		Entries:         entriesResult.StandardOutput,
		IntentToAddDiff: intentToAddResult.StandardOutput,
		ResolveUndo:     resolveUndoResult.StandardOutput,
	}, nil
}

func resolveCheckoutIndexPath(ctx context.Context, executor shared.GitExecutor, repositoryPath string) (string, error) {
	result, err := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{gitRevParseSubcommandConstant, gitPathFlagConstant, gitIndexPathNameConstant},
		WorkingDirectory: repositoryPath,
	})
	if err != nil {
		return "", err
	}
	return resolveStrictSyncIndexPath(repositoryPath, result.StandardOutput)
}

func resolveStrictSyncIndexPath(repositoryPath string, output string) (string, error) {
	indexPath := strings.TrimSuffix(output, "\n")
	if indexPath == "" {
		return "", errors.New("git did not report an index path")
	}
	if !filepath.IsAbs(indexPath) {
		indexPath = filepath.Join(repositoryPath, indexPath)
	}
	return filepath.Clean(indexPath), nil
}

func commitStrictSyncDirtyCluster(ctx context.Context, executor shared.GitExecutor, repositoryPath string, clusterRoot string, message string, expected strictSyncDirtyClusterCheckpoint) error {
	if commitExecutor, available := executor.(strictSyncDirtyClusterCommitExecutor); available {
		return commitExecutor.commitStrictSyncDirtyCluster(ctx, repositoryPath, clusterRoot, message, expected)
	}
	return commitStrictSyncDirtyClusterWithLockedIndex(ctx, executor, repositoryPath, clusterRoot, message, expected)
}

func commitStrictSyncDirtyClusterWithLockedIndex(ctx context.Context, executor shared.GitExecutor, repositoryPath string, clusterRoot string, message string, expected strictSyncDirtyClusterCheckpoint) (resultErr error) {
	indexLock, lockErr := acquireStrictSyncIndexLock(expected.IndexPath)
	if lockErr != nil {
		if errors.Is(lockErr, os.ErrExist) {
			ownershipErr := fmt.Errorf(
				strictSyncDirtyClusterStateTemplate,
				repositoryPath,
				clusterRoot,
				fmt.Sprintf("index lock %s appeared before commit", expected.IndexPath+gitIndexLockSuffixConstant),
			)
			return markStrictSyncOwnershipLost(ctx, ownershipErr)
		}
		return fmt.Errorf(strictSyncDirtyClusterLockTemplate, expected.IndexPath, lockErr)
	}
	defer func() {
		if unlockErr := indexLock.release(); unlockErr != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf(strictSyncDirtyClusterUnlockTemplate, indexLock.lockPath, unlockErr))
		}
	}()

	if ownershipErr := validateStrictSyncDirtyClusterCheckpoint(ctx, executor, repositoryPath, clusterRoot, expected); ownershipErr != nil {
		return ownershipErr
	}
	if copyErr := indexLock.copyIndex(); copyErr != nil {
		return copyErr
	}
	return executeGitDetails(ctx, executor, execshell.CommandDetails{
		Arguments:        []string{gitCommitSubcommandConstant, gitCommitMessageFlagConstant, message},
		WorkingDirectory: repositoryPath,
		EnvironmentVariables: map[string]string{
			gitIndexFileEnvironmentNameConstant: indexLock.lockPath,
		},
	})
}

func acquireStrictSyncIndexLock(indexPath string) (*strictSyncIndexLock, error) {
	lockPath := indexPath + gitIndexLockSuffixConstant
	lockFile, lockErr := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if lockErr != nil {
		return nil, lockErr
	}
	return &strictSyncIndexLock{
		indexPath: indexPath,
		lockPath:  lockPath,
		file:      lockFile,
	}, nil
}

func (indexLock *strictSyncIndexLock) copyIndex() error {
	file := indexLock.file
	indexLock.file = nil
	return copyStrictSyncIndex(indexLock.indexPath, file)
}

func copyStrictSyncIndex(indexPath string, target *os.File) error {
	source, sourceErr := os.Open(indexPath)
	if sourceErr != nil {
		return fmt.Errorf(strictSyncDirtyClusterCopyTemplate, indexPath, errors.Join(sourceErr, target.Close()))
	}
	_, copyErr := io.Copy(target, source)
	if combinedErr := errors.Join(copyErr, source.Close(), target.Close()); combinedErr != nil {
		return fmt.Errorf(strictSyncDirtyClusterCopyTemplate, indexPath, combinedErr)
	}
	return nil
}

func (indexLock *strictSyncIndexLock) release() error {
	var closeErr error
	if indexLock.file != nil {
		closeErr = indexLock.file.Close()
		indexLock.file = nil
	}
	if indexLock.lockPath == "" {
		return closeErr
	}
	removeErr := os.Remove(indexLock.lockPath)
	if errors.Is(removeErr, os.ErrNotExist) {
		removeErr = nil
	}
	return errors.Join(closeErr, removeErr)
}

func strictSyncCheckoutName(branchName string) string {
	trimmedBranch := strings.TrimSpace(branchName)
	if trimmedBranch == "" || trimmedBranch == gitHeadReferenceConstant {
		return "detached HEAD"
	}
	return fmt.Sprintf("branch %q", trimmedBranch)
}

func parseStrictSyncNULTerminatedPaths(output string) ([]string, error) {
	if output == "" {
		return nil, nil
	}
	if !strings.HasSuffix(output, "\x00") {
		return nil, errors.New("staged path output is not NUL terminated")
	}
	records := strings.Split(output[:len(output)-1], "\x00")
	paths := make([]string, 0, len(records))
	for recordIndex := range records {
		normalizedPath := normalizeSyncStatusPath(records[recordIndex])
		if normalizedPath == "" {
			return nil, fmt.Errorf("staged path record %d is empty", recordIndex+1)
		}
		paths = append(paths, normalizedPath)
	}
	return paths, nil
}

func filterIgnoredUntrackedSyncStatusEntries(statusEntries []string) []string {
	stageableEntries := make([]string, 0, len(statusEntries))
	for entryIndex := range statusEntries {
		entry := statusEntries[entryIndex]
		if strings.HasPrefix(strings.TrimLeft(entry, " \t"), "!!") {
			continue
		}
		stageableEntries = append(stageableEntries, entry)
	}
	return stageableEntries
}

func prepareStrictSyncBranchForDirtyWork(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, remoteName string, baseBranch string, branchName string, startPoint strictSyncDirtyBranchStartPoint, commitMessages worktreeAdoptionCommitMessageOptions) error {
	remoteReference := fmt.Sprintf("%s/%s", remoteName, branchName)
	remoteExists, remoteExistsErr := remoteReferenceExists(ctx, environment.GitExecutor, repository.Path, remoteReference)
	if remoteExistsErr != nil {
		return remoteExistsErr
	}

	if remoteExists {
		if branchName == baseBranch {
			return switchToLocalOrRemoteBranchWithAdoption(ctx, environment, repository, remoteName, branchName, commitMessages)
		}
		repositoryIdentifier, identifierErr := strictSyncRepositoryIdentifier(ctx, environment, repository, remoteName)
		if identifierErr != nil {
			return identifierErr
		}
		openPullRequest, pullRequestErr := openPullRequestForBranch(ctx, environment, repositoryIdentifier, branchName)
		if pullRequestErr != nil {
			return pullRequestErr
		}
		if openPullRequest == nil {
			mergedPullRequest, mergedPullRequestErr := mergedPullRequestForCurrentBranchTip(ctx, environment, repository, repositoryIdentifier, remoteName, branchName)
			if mergedPullRequestErr != nil {
				return mergedPullRequestErr
			}
			if mergedPullRequest != nil {
				return fmt.Errorf(strictSyncStackedMergedDirtyTemplate, branchName)
			}
		}
		return switchToLocalOrRemoteBranchWithAdoption(ctx, environment, repository, remoteName, branchName, commitMessages)
	}

	localExists, localExistsErr := localBranchExists(ctx, environment.GitExecutor, repository.Path, branchName)
	if localExistsErr != nil {
		return localExistsErr
	}
	if localExists {
		return switchToLocalOrRemoteBranchWithAdoption(ctx, environment, repository, remoteName, branchName, commitMessages)
	}

	if startPoint == strictSyncDirtyBranchStartCurrentCheckout {
		return createStrictSyncBranchFromCurrentCheckout(ctx, environment.GitExecutor, repository.Path, branchName)
	}
	baseReference := fmt.Sprintf("%s/%s", remoteName, baseBranch)
	baseExists, baseExistsErr := remoteReferenceExists(ctx, environment.GitExecutor, repository.Path, baseReference)
	if baseExistsErr != nil {
		return baseExistsErr
	}
	if !baseExists {
		return fmt.Errorf("remote base branch %q does not exist", baseReference)
	}
	return createStrictSyncBranchFromReference(ctx, environment.GitExecutor, repository.Path, branchName, baseReference)
}

func createStrictSyncBranchFromCurrentCheckout(ctx context.Context, executor shared.GitExecutor, repositoryPath string, branchName string) error {
	return executeGit(ctx, executor, repositoryPath, []string{gitSwitchSubcommandConstant, gitCreateBranchFlagConstant, branchName})
}

func createStrictSyncBranchFromReference(ctx context.Context, executor shared.GitExecutor, repositoryPath string, branchName string, startReference string) error {
	return executeGit(ctx, executor, repositoryPath, []string{gitSwitchSubcommandConstant, gitCreateBranchFlagConstant, branchName, startReference})
}

func buildSyncCommitClusters(statusEntries []string) []syncCommitCluster {
	if len(statusEntries) == 0 {
		return nil
	}

	clusterIndexes := map[string]int{}
	seenPaths := map[string]map[string]struct{}{}
	clusters := []syncCommitCluster{}
	for entryIndex := range statusEntries {
		entry := statusEntries[entryIndex]
		if entry == "" {
			continue
		}
		statusPath := normalizeSyncStatusPath(worktree.StatusEntryPath(entry))
		if statusPath == "" {
			continue
		}
		clusterRoot, _, _ := strings.Cut(statusPath, "/")
		clusterIndex, exists := clusterIndexes[clusterRoot]
		if !exists {
			clusterIndex = len(clusters)
			clusterIndexes[clusterRoot] = clusterIndex
			seenPaths[clusterRoot] = map[string]struct{}{}
			clusters = append(clusters, syncCommitCluster{Root: clusterRoot})
		}

		paths := syncStatusEntryPaths(entry)
		trackedEntries, untrackedEntries := worktree.SplitStatusEntries([]string{entry}, nil)
		tracked := len(trackedEntries) > 0
		if !tracked && len(untrackedEntries) == 0 {
			continue
		}
		for pathIndex := range paths {
			normalizedPath := normalizeSyncStatusPath(paths[pathIndex])
			if normalizedPath == "" {
				continue
			}
			if _, exists := seenPaths[clusterRoot][normalizedPath]; exists {
				continue
			}
			seenPaths[clusterRoot][normalizedPath] = struct{}{}
			if tracked {
				clusters[clusterIndex].TrackedPaths = append(clusters[clusterIndex].TrackedPaths, normalizedPath)
				continue
			}
			clusters[clusterIndex].UntrackedPaths = append(clusters[clusterIndex].UntrackedPaths, normalizedPath)
		}
	}

	return clusters
}

func generatedSyncBranchName(ctx context.Context, executor shared.GitExecutor, repositoryPath string, options worktreeAdoptionCommitMessageOptions) (string, error) {
	message, messageErr := generateSyncBranchMessage(ctx, executor, repositoryPath, options)
	if messageErr != nil {
		return "", fmt.Errorf(strictSyncGeneratedBranchFailure, messageErr)
	}
	slug := syncBranchSlug(syncBranchSemanticSubject(message))
	if slug == "" {
		slug = strictSyncGeneratedSemanticFallback
	}
	slug = truncateSyncBranchSlug(slug, "")
	return strings.Join([]string{strictSyncGeneratedBranchPrefix, slug}, "/"), nil
}

func generateSyncBranchMessage(ctx context.Context, executor shared.GitExecutor, repositoryPath string, options worktreeAdoptionCommitMessageOptions) (string, error) {
	client, clientErr := resolveCommitMessageClient(options)
	if clientErr != nil {
		return "", clientErr
	}
	generator := commitmsg.Generator{
		GitExecutor: executor,
		Client:      client,
	}
	result, generateErr := generator.Generate(ctx, commitmsg.Options{
		RepositoryPath: repositoryPath,
		Source:         commitmsg.DiffSourceAll,
		MaxTokens:      options.MaxTokens,
	})
	if generateErr != nil {
		return "", generateErr
	}
	return result.Message, nil
}

func selectGeneratedSyncBranchName(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, remoteName string, options worktreeAdoptionCommitMessageOptions) (string, error) {
	initialBranchName, initialBranchErr := generatedSyncBranchName(ctx, environment.GitExecutor, repository.Path, options)
	if initialBranchErr != nil {
		return "", initialBranchErr
	}
	return selectSyncBranchName(ctx, environment, repository, remoteName, initialBranchName)
}

func selectSyncBranchName(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, remoteName string, initialBranchName string) (string, error) {
	for candidateIndex := 0; candidateIndex < strictSyncGeneratedBranchLimit; candidateIndex++ {
		candidateBranchName := generatedSyncBranchCandidateName(initialBranchName, candidateIndex)
		remoteReference := fmt.Sprintf("%s/%s", remoteName, candidateBranchName)
		remoteExists, remoteExistsErr := remoteReferenceExists(ctx, environment.GitExecutor, repository.Path, remoteReference)
		if remoteExistsErr != nil {
			return "", remoteExistsErr
		}
		if !remoteExists {
			localExists, localExistsErr := localBranchExists(ctx, environment.GitExecutor, repository.Path, candidateBranchName)
			if localExistsErr != nil {
				return "", localExistsErr
			}
			if localExists {
				continue
			}
			// A narrow fetch can omit an existing remote branch from tracking refs.
			remoteRef := gitBranchReferencePrefix + candidateBranchName
			remoteResult, remoteErr := environment.GitExecutor.ExecuteGit(ctx, execshell.CommandDetails{
				Arguments:        []string{gitLSRemoteSubcommandConstant, remoteName, remoteRef},
				WorkingDirectory: repository.Path,
			})
			if remoteErr != nil {
				return "", fmt.Errorf("check generated branch %q on %q: %w", candidateBranchName, remoteName, remoteErr)
			}
			if strings.TrimSpace(remoteResult.StandardOutput) == "" {
				return candidateBranchName, nil
			}
			fields := strings.Fields(remoteResult.StandardOutput)
			if len(fields) != 2 || fields[1] != remoteRef {
				return "", fmt.Errorf("invalid remote branch response for %q", remoteRef)
			}
		}
	}
	return "", fmt.Errorf(strictSyncGeneratedBranchLimitMessage, initialBranchName)
}

func generatedSyncBranchCandidateName(initialBranchName string, candidateIndex int) string {
	if candidateIndex == 0 {
		return initialBranchName
	}
	suffix := fmt.Sprintf("-%d", candidateIndex+1)
	prefix, slug, found := strings.Cut(initialBranchName, "/")
	if !found {
		return truncateSyncBranchSlug(initialBranchName, suffix) + suffix
	}
	return prefix + "/" + truncateSyncBranchSlug(slug, suffix) + suffix
}

func truncateSyncBranchSlug(slug string, suffix string) string {
	availableLength := strictSyncGeneratedSemanticSlugLimit - len(suffix)
	if availableLength <= 0 {
		return strictSyncGeneratedSemanticFallback
	}
	trimmedSlug := strings.Trim(slug, "-")
	if len(trimmedSlug) <= availableLength {
		if trimmedSlug == "" {
			return strictSyncGeneratedSemanticFallback
		}
		return trimmedSlug
	}
	rawTruncated := trimmedSlug[:availableLength]
	truncated := strings.Trim(rawTruncated, "-")
	if trimmedSlug[availableLength] != '-' && !strings.HasSuffix(rawTruncated, "-") {
		if separatorIndex := strings.LastIndex(truncated, "-"); separatorIndex > 0 {
			truncated = strings.Trim(truncated[:separatorIndex], "-")
		}
	}
	if truncated == "" {
		return strictSyncGeneratedSemanticFallback
	}
	return truncated
}

func syncBranchSemanticSubject(message string) string {
	lines := strings.Split(message, "\n")
	for lineIndex := range lines {
		trimmed := strings.TrimSpace(lines[lineIndex])
		if trimmed == "" {
			continue
		}
		return strings.TrimSpace(stripConventionalCommitPrefix(trimmed))
	}
	return ""
}

func stripConventionalCommitPrefix(subject string) string {
	colonIndex := strings.Index(subject, ":")
	if colonIndex <= 0 {
		return subject
	}
	prefix := strings.TrimSpace(subject[:colonIndex])
	normalizedType := strings.TrimSuffix(prefix, "!")
	if scopeIndex := strings.Index(normalizedType, "("); scopeIndex >= 0 {
		if !strings.HasSuffix(normalizedType, ")") {
			return subject
		}
		normalizedType = strings.TrimSpace(normalizedType[:scopeIndex])
	}
	if _, exists := syncConventionalCommitTypes[normalizedType]; !exists {
		return subject
	}
	return subject[colonIndex+1:]
}

func syncStatusEntriesHaveConflicts(statusEntries []string) bool {
	for entryIndex := range statusEntries {
		if syncStatusEntryHasConflict(statusEntries[entryIndex]) {
			return true
		}
	}
	return false
}

func syncStatusEntryHasConflict(statusEntry string) bool {
	trimmed := strings.TrimSpace(statusEntry)
	if len(trimmed) < 2 {
		return false
	}
	indexStatus := trimmed[0]
	worktreeStatus := trimmed[1]
	return indexStatus == 'U' || worktreeStatus == 'U' || (indexStatus == 'A' && worktreeStatus == 'A') || (indexStatus == 'D' && worktreeStatus == 'D')
}

func syncStatusEntryPaths(statusEntry string) []string {
	return worktree.StatusEntryPaths(statusEntry)
}

func normalizeSyncStatusPath(path string) string {
	if path == "" {
		return ""
	}
	normalized := filepath.ToSlash(filepath.Clean(path))
	if normalized == "." {
		return ""
	}
	return strings.TrimPrefix(normalized, "./")
}

func syncBranchSlug(value string) string {
	lowerValue := strings.ToLower(strings.TrimSpace(value))
	slugBuilder := strings.Builder{}
	lastWasSeparator := false
	for characterIndex := 0; characterIndex < len(lowerValue); characterIndex++ {
		character := lowerValue[characterIndex]
		if syncSlugCharacterAllowed(character) {
			slugBuilder.WriteByte(character)
			lastWasSeparator = false
			continue
		}
		if slugBuilder.Len() == 0 || lastWasSeparator {
			continue
		}
		slugBuilder.WriteByte('-')
		lastWasSeparator = true
	}
	return strings.Trim(slugBuilder.String(), "-")
}

func syncSlugCharacterAllowed(character byte) bool {
	return (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9')
}
