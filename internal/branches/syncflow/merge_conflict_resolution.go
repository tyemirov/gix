package syncflow

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/repos/shared"
	"github.com/tyemirov/gix/internal/workflow"
	"github.com/tyemirov/utils/llm"
)

const (
	gitDiffNameOnlyFlagConstant                 = "--name-only"
	gitDiffFilterUnmergedFlagConstant           = "--diff-filter=U"
	gitLsFilesSubcommandConstant                = "ls-files"
	gitLsFilesUnmergedFlagConstant              = "-u"
	gitShowSubcommandConstant                   = "show"
	gitCheckoutSubcommandConstant               = "checkout"
	gitCheckoutConflictDiff3FlagConstant        = "--conflict=diff3"
	gitRmSubcommandConstant                     = "rm"
	gitRmForceFlagConstant                      = "-f"
	gitCommitNoEditFlagConstant                 = "--no-edit"
	gitMergeAbortFlagConstant                   = "--abort"
	gitMergeHeadReferenceConstant               = "MERGE_HEAD"
	gitDiffCachedFlagConstant                   = "--cached"
	gitDiffCheckFlagConstant                    = "--check"
	mergeConflictResolutionMaxSemanticAttempts  = 4
	mergeConflictResolutionFailureTemplate      = "failed to resolve merge conflicts: %w"
	mergeConflictResolutionInspectFailure       = "inspect unmerged files: %w"
	mergeConflictResolutionStageInspectTemplate = "inspect conflict stages for %s: %w"
	mergeConflictResolutionStageReadTemplate    = "read %s stage %d: %w"
	mergeConflictResolutionWorktreeReadTemplate = "read conflicted worktree file %s: %w"
	mergeConflictResolutionDiff3Template        = "render diff3 conflict regions for %s: %w"
	mergeConflictResolutionEmptyResponse        = "llm returned an empty merge resolution for %s"
	mergeConflictResolutionExhaustedTemplate    = "semantic resolution for %s conflict region %d exhausted %d semantic attempts: %w"
	mergeConflictResolutionStructureTemplate    = "conflicted worktree file %s has invalid conflict marker structure"
	mergeConflictResolutionWriteTemplate        = "write resolved merge file %s: %w"
	mergeConflictResolutionStageTemplate        = "stage resolved merge file %s: %w"
	mergeConflictResolutionDeleteTemplate       = "stage deleted merge file %s: %w"
	mergeConflictResolutionIndexCheckTemplate   = "validate resolved merge index: %w"
	mergeConflictResolutionIndexPathsTemplate   = "inspect resolved merge index paths: %w"
	mergeConflictParentResolveTemplate          = "resolve incoming merge parent %s: %w"
	mergeConflictResolutionParentCheckTemplate  = "validate resolved merge path %s against incoming parent %s: %w"
	mergeConflictResolutionCommitTemplate       = "complete resolved merge commit: %w"
	mergeConflictResolutionPathTemplate         = "invalid conflicted path %q"
	mergeConflictResolutionTimeoutTemplate      = "AI merge resolution timed out after %s"
	mergeConflictResolutionCanceledMessage      = "AI merge resolution was canceled"
	mergeConflictResolutionStateInspectTemplate = "inspect operation-owned merge state: %w"
	mergeConflictResolutionRollbackTemplate     = "All automatic merge resolution strategies stopped after: %s. The failed merge was aborted as the final recovery strategy; branch %s was restored to its pre-merge state and gix did not push."
	mergeConflictResolutionRollbackFailure      = "automatic merge rollback failed: %w"
	mergeConflictResolutionHandoffTemplate      = "All automatic merge resolution strategies stopped after: %s. Final recovery rollback also failed: %s. gix did not push. Inspect git status before manual recovery."
	mergeConflictResolutionAbsentStage          = "(file absent in this stage)"
	mergeConflictResolutionProgressMaximum      = 10 * time.Second
	mergeConflictResolutionRollbackTimeout      = 30 * time.Second
	mergeConflictUnresolvedPathTemplate         = "%s keeps its conflict: %s"
	mergeConflictStartMarker                    = "<<<<<<<"
	mergeConflictMarkerTextError                = "source text of %s contains a conflict marker and requires an explicit Git resolution"
	gitDiffCheckFailureExitCode                 = 2
)

var (
	errMergeConflictResolutionDeadline = errors.New("AI merge resolution deadline exceeded")
	errMergeRequestsStopped            = errors.New("no model request after an earlier provider failure")
	errMergeLinkedPaths                = errors.New("structural conflict requires an explicit Git resolution of linked paths")
)

type mergeConflictResolutionService struct {
	executor        shared.GitExecutor
	repositoryPath  string
	commitMessages  worktreeAdoptionCommitMessageOptions
	reporter        mergeConflictResolutionReporter
	resolvedSources map[string]mergeConflictFile
	// editEvidence holds the strict-sync edit-time sources; Resolve requires it.
	editEvidence *mergeEditEvidence
	// changeDater dates the source changes of each planned region.
	changeDater mergeChangeDater
}

type mergeConflictResolutionReporter func(level shared.EventLevel, code string, message string, details map[string]string)

type mergeConflictResolutionClientProvider func() (llm.ChatClient, error)

type mergeConflictResolutionOptions struct {
	SourceReference string
	TargetBranch    string
	Completion      mergeConflictCompletion
}

type mergeConflictCompletion uint8

const (
	mergeConflictCompletionCommit mergeConflictCompletion = iota
	mergeConflictCompletionPreserveIndex
)

// mergeConflictUnresolvedError lists the files that stay unmerged after a stash
// restoration processed every conflicted file.
type mergeConflictUnresolvedError struct {
	Paths  []string
	Causes []error
}

func (unresolved *mergeConflictUnresolvedError) Error() string {
	return errors.Join(unresolved.Causes...).Error()
}

func (unresolved *mergeConflictUnresolvedError) Unwrap() []error {
	return unresolved.Causes
}

type mergeConflictFile struct {
	Path            string
	Base            string
	Ours            string
	OursPresent     bool
	BasePresent     bool
	TheirsPresent   bool
	Theirs          string
	WorktreeContent string
	Renumbered      []mergeConflictRenumberedIssue
}

type mergeConflictFileResolution struct {
	Delete     bool
	Content    string
	Renumbered []mergeConflictRenumberedIssue
}

type mergeConflictDocument struct {
	NonConflictingRegions []string
	ConflictRegions       []mergeConflictRegion
}

type mergeConflictRegion struct {
	Ours        string `json:"ours"`
	Base        string `json:"base"`
	BasePresent bool   `json:"base_present"`
	Theirs      string `json:"theirs"`
}

type mergeConflictMarkerState uint8

const (
	mergeConflictMarkerStateOutside mergeConflictMarkerState = iota
	mergeConflictMarkerStateOurs
	mergeConflictMarkerStateBase
	mergeConflictMarkerStateTheirs
)

func resolveMergeConflictOrError(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, executor shared.GitExecutor, repositoryPath string, sourceReference string, targetBranch string, conflictMessage string, commitMessages worktreeAdoptionCommitMessageOptions, mergeErr error) error {
	service := mergeConflictResolutionService{
		executor:       executor,
		repositoryPath: repositoryPath,
		commitMessages: commitMessages,
		reporter: func(level shared.EventLevel, code string, message string, details map[string]string) {
			environment.ReportRepositoryEvent(repository, level, code, message, details)
		},
	}
	if transaction, found := strictSyncTransactionFromContext(ctx); found {
		service.editEvidence = transaction.editEvidence
	}
	conflictObserved, resolveErr := service.Resolve(ctx, mergeConflictResolutionOptions{
		SourceReference: sourceReference,
		TargetBranch:    targetBranch,
	})
	if resolveErr != nil {
		rollbackRequired := conflictObserved
		if !rollbackRequired {
			var mergeStateErr error
			rollbackRequired, mergeStateErr = service.operationOwnedMergeInProgress(ctx)
			if mergeStateErr != nil {
				service.reportMergeConflictHandoff(resolveErr, mergeStateErr, sourceReference, targetBranch)
				resolveErr = errors.Join(resolveErr, mergeStateErr)
			}
		}
		if rollbackRequired {
			rollbackErr := service.rollbackFailedMerge(ctx, resolveErr, sourceReference, targetBranch)
			if rollbackErr != nil {
				resolveErr = errors.Join(resolveErr, rollbackErr)
			}
		}
		return fmt.Errorf("%s: %w", conflictMessage, errors.Join(fmt.Errorf(mergeConflictResolutionFailureTemplate, resolveErr), mergeErr))
	}
	if !conflictObserved {
		return fmt.Errorf("%s: %w", conflictMessage, mergeErr)
	}
	return nil
}

func (service mergeConflictResolutionService) operationOwnedMergeInProgress(ctx context.Context) (bool, error) {
	inspectionContext, cancelInspection := context.WithTimeout(context.WithoutCancel(ctx), mergeConflictResolutionRollbackTimeout)
	defer cancelInspection()

	_, inspectionErr := service.executor.ExecuteGit(inspectionContext, execshell.CommandDetails{
		Arguments:            []string{gitRevParseSubcommandConstant, gitVerifyFlagConstant, gitRevParseQuietFlagConstant, gitMergeHeadReferenceConstant},
		WorkingDirectory:     service.repositoryPath,
		EnvironmentVariables: map[string]string{gitLiteralPathspecsEnvironment: "1"},
	})
	if inspectionErr == nil {
		return true, nil
	}
	var commandFailure execshell.CommandFailedError
	if errors.As(inspectionErr, &commandFailure) && commandFailure.Result.ExitCode == 1 {
		return false, nil
	}
	return false, fmt.Errorf(mergeConflictResolutionStateInspectTemplate, inspectionErr)
}

func (service mergeConflictResolutionService) Resolve(ctx context.Context, options mergeConflictResolutionOptions) (bool, error) {
	timeout := worktreeAdoptionMessageTimeout(service.commitMessages)
	paths, pathsErr := service.unmergedPaths(ctx)
	if pathsErr != nil {
		return false, service.normalizeResolutionError(ctx, fmt.Errorf(mergeConflictResolutionInspectFailure, pathsErr))
	}
	if len(paths) == 0 {
		return false, nil
	}
	service.reportConflictDetected(paths, options, timeout)
	if linkErr := service.rejectSymbolicLinkConflicts(paths); linkErr != nil {
		return true, linkErr
	}
	service.resolvedSources = make(map[string]mergeConflictFile)
	incomingParentCommit, incomingParentErr := service.resolveIncomingParentCommit(ctx, options)
	if incomingParentErr != nil {
		return true, service.normalizeResolutionError(ctx, incomingParentErr)
	}
	changeDater, changeDaterErr := service.newChangeDater(ctx, options, incomingParentCommit)
	if changeDaterErr != nil {
		return true, service.normalizeResolutionError(ctx, changeDaterErr)
	}
	service.changeDater = changeDater

	var client llm.ChatClient
	var providerErr error
	clientProvider := func() (llm.ChatClient, error) {
		if providerErr != nil {
			return nil, errMergeRequestsStopped
		}
		if client != nil {
			return client, nil
		}
		client, providerErr = resolveMergeConflictResolutionClient(service.commitMessages)
		return client, providerErr
	}

	unresolved := &mergeConflictUnresolvedError{}
	for pathIndex := range paths {
		conflictFile, conflictFileErr := service.collectConflictFile(ctx, paths[pathIndex])
		if conflictFileErr != nil {
			return true, service.normalizeResolutionError(ctx, conflictFileErr)
		}
		resolution, resolutionErr := service.resolveConflictFile(ctx, clientProvider, options, conflictFile, timeout)
		if resolutionErr == nil && !resolution.Delete {
			resolutionErr = validateAssembledMergeFile(conflictFile, resolution.Content)
		}
		if resolutionErr != nil {
			if options.Completion != mergeConflictCompletionPreserveIndex || mergeConflictStopsRestoration(ctx, resolutionErr) {
				return true, service.normalizeResolutionError(ctx, resolutionErr)
			}
			if errors.Is(resolutionErr, errMergeProviderRequest) {
				providerErr = resolutionErr
			}
			unresolved.Paths = append(unresolved.Paths, conflictFile.Path)
			unresolved.Causes = append(unresolved.Causes, resolutionErr)
			service.report(shared.EventLevelWarn, shared.EventCodeAIMergeResolution,
				fmt.Sprintf(mergeConflictUnresolvedPathTemplate, conflictFile.Path, strings.ReplaceAll(strings.TrimSpace(resolutionErr.Error()), "\n", "; ")),
				map[string]string{"path": conflictFile.Path, "reason": resolutionErr.Error()})
			continue
		}
		if resolution.Delete {
			if deleteErr := service.stageDeletedFile(ctx, conflictFile.Path); deleteErr != nil {
				return true, service.normalizeResolutionError(ctx, deleteErr)
			}
		} else {
			if writeErr := service.writeResolvedFile(conflictFile.Path, resolution.Content); writeErr != nil {
				return true, service.normalizeResolutionError(ctx, writeErr)
			}
			if stageErr := service.stageResolvedFile(ctx, conflictFile.Path); stageErr != nil {
				return true, service.normalizeResolutionError(ctx, stageErr)
			}
			service.reportRenumberedIssues(conflictFile.Path, resolution.Renumbered)
		}
		service.resolvedSources[conflictFile.Path] = conflictFile
	}

	remainingPaths, remainingErr := service.unmergedPaths(ctx)
	if remainingErr != nil {
		return true, service.normalizeResolutionError(ctx, fmt.Errorf(mergeConflictResolutionInspectFailure, remainingErr))
	}
	if !slices.Equal(remainingPaths, unresolved.Paths) {
		return true, fmt.Errorf("unresolved merge conflicts remain: %s", strings.Join(remainingPaths, ", "))
	}
	if indexCheckErr := service.validateResolvedMergeIndex(ctx, options.SourceReference, incomingParentCommit); indexCheckErr != nil {
		return true, service.normalizeResolutionError(ctx, indexCheckErr)
	}
	if len(unresolved.Paths) > 0 {
		return true, unresolved
	}

	if options.Completion == mergeConflictCompletionPreserveIndex {
		service.report(shared.EventLevelInfo, shared.EventCodeAIMergeResolution, "all conflict resolution strategies validated; restoring the original Git index", map[string]string{
			"paths": strings.Join(paths, ", "),
		})
	} else {
		service.report(shared.EventLevelInfo, shared.EventCodeAIMergeResolution, "all conflict resolution strategies validated; completing merge commit", map[string]string{
			"paths": strings.Join(paths, ", "),
		})
		if commitErr := executeGit(ctx, service.executor, service.repositoryPath, []string{gitCommitSubcommandConstant, gitCommitNoEditFlagConstant}); commitErr != nil {
			return true, service.normalizeResolutionError(ctx, fmt.Errorf(mergeConflictResolutionCommitTemplate, commitErr))
		}
	}
	service.report(shared.EventLevelInfo, shared.EventCodeAIMergeResolution, "merge conflict resolution completed", map[string]string{
		"paths": strings.Join(paths, ", "),
	})
	return true, nil
}

// rejectSymbolicLinkConflicts stops before any file write, because a write to a
// symbolic link changes its target instead of the link.
func (service mergeConflictResolutionService) rejectSymbolicLinkConflicts(paths []string) error {
	for _, path := range paths {
		info, err := os.Lstat(filepath.Join(service.repositoryPath, path))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect conflict file type for %q: %w", path, err)
		}
		if info.Mode().Type() == os.ModeSymlink {
			return fmt.Errorf("symbolic link conflict for %q requires an explicit Git resolution", path)
		}
	}
	return nil
}

// mergeConflictStopsRestoration separates failures that stop a stash restoration
// from a file that stays unmerged. Linked paths stop it because the original
// staged changes can name a path that the destination moved.
func mergeConflictStopsRestoration(ctx context.Context, resolutionErr error) bool {
	var commandFailure execshell.CommandFailedError
	var executionFailure execshell.CommandExecutionError
	var fileFailure *fs.PathError
	return ctx.Err() != nil || errors.Is(resolutionErr, errMergeLinkedPaths) || errors.As(resolutionErr, &commandFailure) || errors.As(resolutionErr, &executionFailure) || errors.As(resolutionErr, &fileFailure)
}

func (service mergeConflictResolutionService) resolveIncomingParentCommit(ctx context.Context, options mergeConflictResolutionOptions) (string, error) {
	incomingParentReference := strings.TrimSpace(options.SourceReference)
	if options.Completion == mergeConflictCompletionCommit {
		incomingParentReference = gitMergeHeadReferenceConstant
	}
	result, resolveErr := service.executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments: []string{
			gitRevParseSubcommandConstant,
			gitVerifyFlagConstant,
			gitEndOfOptionsFlagConstant,
			incomingParentReference + gitCommitPeelSuffixConstant,
		},
		WorkingDirectory:     service.repositoryPath,
		EnvironmentVariables: map[string]string{gitLiteralPathspecsEnvironment: "1"},
	})
	if resolveErr != nil {
		return "", fmt.Errorf(mergeConflictParentResolveTemplate, incomingParentReference, resolveErr)
	}
	incomingParentCommit := strings.TrimSpace(result.StandardOutput)
	if incomingParentCommit == "" {
		return "", fmt.Errorf(mergeConflictParentResolveTemplate, incomingParentReference, errors.New("git returned an empty commit identifier"))
	}
	return incomingParentCommit, nil
}

func (service mergeConflictResolutionService) validateResolvedMergeIndex(ctx context.Context, sourceReference string, incomingParentCommit string) error {
	indexCheckErr := executeGit(ctx, service.executor, service.repositoryPath, []string{
		gitDiffSubcommandConstant,
		gitDiffCachedFlagConstant,
		gitDiffCheckFlagConstant,
	})
	if indexCheckErr == nil {
		return nil
	}

	stagedPathsResult, stagedPathsErr := service.executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments: []string{
			gitDiffSubcommandConstant,
			gitDiffCachedFlagConstant,
			gitDiffNameOnlyFlagConstant,
			gitDiffNoRenamesFlagConstant,
			gitNullOutputFlagConstant,
			gitPathspecSeparatorConstant,
		},
		WorkingDirectory:     service.repositoryPath,
		EnvironmentVariables: map[string]string{gitLiteralPathspecsEnvironment: "1"},
	})
	if stagedPathsErr != nil {
		return fmt.Errorf(
			mergeConflictResolutionIndexCheckTemplate,
			errors.Join(indexCheckErr, fmt.Errorf(mergeConflictResolutionIndexPathsTemplate, stagedPathsErr)),
		)
	}
	stagedPaths, stagedPathsParseErr := parseStrictSyncNULTerminatedPaths(stagedPathsResult.StandardOutput)
	if stagedPathsParseErr != nil {
		return fmt.Errorf(
			mergeConflictResolutionIndexCheckTemplate,
			errors.Join(indexCheckErr, fmt.Errorf(mergeConflictResolutionIndexPathsTemplate, stagedPathsParseErr)),
		)
	}
	if len(stagedPaths) == 0 {
		return fmt.Errorf(mergeConflictResolutionIndexCheckTemplate, indexCheckErr)
	}

	for pathIndex := range stagedPaths {
		path := stagedPaths[pathIndex]
		currentParentCheckErr := service.executeGitForPath(ctx, path, gitDiffSubcommandConstant, gitDiffCachedFlagConstant, gitDiffCheckFlagConstant)
		if currentParentCheckErr == nil {
			continue
		}

		incomingParentCheckErr := service.executeGitForPath(ctx, path, gitDiffSubcommandConstant, gitDiffCachedFlagConstant, gitDiffCheckFlagConstant, incomingParentCommit)
		if incomingParentCheckErr != nil && !inheritedWhitespaceErrors(path, currentParentCheckErr, incomingParentCheckErr) {
			return fmt.Errorf(
				mergeConflictResolutionIndexCheckTemplate,
				errors.Join(
					currentParentCheckErr,
					fmt.Errorf(mergeConflictResolutionParentCheckTemplate, path, strings.TrimSpace(sourceReference), incomingParentCheckErr),
				),
			)
		}

		service.report(
			shared.EventLevelInfo,
			shared.EventCodeAIMergeValidation,
			fmt.Sprintf("accepted inherited whitespace for %s from incoming parent %s", path, strings.TrimSpace(sourceReference)),
			map[string]string{
				"path":             path,
				"source_reference": strings.TrimSpace(sourceReference),
			},
		)
	}
	return nil
}

func (service mergeConflictResolutionService) normalizeResolutionError(ctx context.Context, resolutionErr error) error {
	if errors.Is(context.Cause(ctx), context.Canceled) || errors.Is(resolutionErr, context.Canceled) {
		return fmt.Errorf(mergeConflictResolutionCanceledMessage+": %w", resolutionErr)
	}
	if errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		return fmt.Errorf("merge resolution caller deadline exceeded: %w", resolutionErr)
	}
	return resolutionErr
}

// inheritedWhitespaceErrors reports whether each whitespace error in a path comes
// from one parent. Git reports an error that the merge created against both parents.
func inheritedWhitespaceErrors(path string, parentCheckErrs ...error) bool {
	reported := map[string]bool{}
	for _, parentCheckErr := range parentCheckErrs {
		var checkFailure execshell.CommandFailedError
		if !errors.As(parentCheckErr, &checkFailure) || checkFailure.Result.ExitCode != gitDiffCheckFailureExitCode {
			return false
		}
		previouslyReported := len(reported)
		for _, line := range strings.Split(checkFailure.Result.StandardOutput, "\n") {
			if !strings.HasPrefix(line, path+":") {
				continue
			}
			if reported[line] {
				return false
			}
			reported[line] = true
		}
		if len(reported) == previouslyReported {
			return false
		}
	}
	return true
}

func (service mergeConflictResolutionService) reportConflictDetected(paths []string, options mergeConflictResolutionOptions, timeout time.Duration) {
	pathNoun := "paths"
	if len(paths) == 1 {
		pathNoun = "path"
	}
	operation := fmt.Sprintf("merging %s into %s", strings.TrimSpace(options.SourceReference), strings.TrimSpace(options.TargetBranch))
	if options.Completion == mergeConflictCompletionPreserveIndex {
		operation = fmt.Sprintf("restoring stash %s on %s", strings.TrimSpace(options.SourceReference), strings.TrimSpace(options.TargetBranch))
	}
	service.report(
		shared.EventLevelInfo,
		shared.EventCodeMergeConflict,
		fmt.Sprintf("detected %d conflicted %s while %s; starting fidelity-first resolution strategies", len(paths), pathNoun, operation),
		map[string]string{
			"paths":            strings.Join(paths, ", "),
			"source_reference": strings.TrimSpace(options.SourceReference),
			"target_branch":    strings.TrimSpace(options.TargetBranch),
			"timeout":          timeout.String(),
		},
	)
}

func (service mergeConflictResolutionService) rollbackFailedMerge(ctx context.Context, resolutionErr error, sourceReference string, targetBranch string) error {
	rollbackContext, cancelRollback := context.WithTimeout(context.WithoutCancel(ctx), mergeConflictResolutionRollbackTimeout)
	defer cancelRollback()

	if abortErr := executeGit(rollbackContext, service.executor, service.repositoryPath, []string{gitMergeSubcommandConstant, gitMergeAbortFlagConstant}); abortErr != nil {
		rollbackErr := fmt.Errorf(mergeConflictResolutionRollbackFailure, abortErr)
		service.reportMergeConflictHandoff(resolutionErr, rollbackErr, sourceReference, targetBranch)
		return rollbackErr
	}
	service.reportMergeConflictRollback(resolutionErr, sourceReference, targetBranch)
	return nil
}

func (service mergeConflictResolutionService) reportMergeConflictRollback(resolutionErr error, sourceReference string, targetBranch string) {
	reason := strings.ReplaceAll(strings.TrimSpace(resolutionErr.Error()), "\n", "; ")
	service.report(
		shared.EventLevelError,
		shared.EventCodeAIMergeRollback,
		fmt.Sprintf(mergeConflictResolutionRollbackTemplate, reason, strings.TrimSpace(targetBranch)),
		map[string]string{
			"source_reference": strings.TrimSpace(sourceReference),
			"target_branch":    strings.TrimSpace(targetBranch),
			"reason":           reason,
		},
	)
}

func (service mergeConflictResolutionService) reportMergeConflictHandoff(resolutionErr error, rollbackErr error, sourceReference string, targetBranch string) {
	reason := strings.ReplaceAll(strings.TrimSpace(resolutionErr.Error()), "\n", "; ")
	rollbackReason := strings.ReplaceAll(strings.TrimSpace(rollbackErr.Error()), "\n", "; ")
	service.report(
		shared.EventLevelError,
		shared.EventCodeAIMergeHandoff,
		fmt.Sprintf(mergeConflictResolutionHandoffTemplate, reason, rollbackReason),
		map[string]string{
			"source_reference": strings.TrimSpace(sourceReference),
			"target_branch":    strings.TrimSpace(targetBranch),
			"reason":           reason,
			"rollback_reason":  rollbackReason,
		},
	)
}

func (service mergeConflictResolutionService) report(level shared.EventLevel, code string, message string, details map[string]string) {
	if service.reporter == nil {
		return
	}
	service.reporter(level, code, message, details)
}

func (service mergeConflictResolutionService) unmergedPaths(ctx context.Context) ([]string, error) {
	result, executionErr := service.executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:            []string{gitDiffSubcommandConstant, gitDiffNameOnlyFlagConstant, gitDiffFilterUnmergedFlagConstant, gitNullOutputFlagConstant},
		WorkingDirectory:     service.repositoryPath,
		EnvironmentVariables: map[string]string{gitLiteralPathspecsEnvironment: "1"},
	})
	if executionErr != nil {
		return nil, executionErr
	}

	return parseStrictSyncNULTerminatedPaths(result.StandardOutput)
}

func (service mergeConflictResolutionService) collectConflictFile(ctx context.Context, path string) (mergeConflictFile, error) {
	stages, stagesErr := service.conflictStages(ctx, path)
	if stagesErr != nil {
		return mergeConflictFile{}, stagesErr
	}

	base, baseErr := service.conflictStageContent(ctx, path, stages, 1)
	if baseErr != nil {
		return mergeConflictFile{}, baseErr
	}
	ours, oursErr := service.conflictStageContent(ctx, path, stages, 2)
	if oursErr != nil {
		return mergeConflictFile{}, oursErr
	}
	theirs, theirsErr := service.conflictStageContent(ctx, path, stages, 3)
	if theirsErr != nil {
		return mergeConflictFile{}, theirsErr
	}
	worktreeContent, worktreeContentErr := service.conflictedWorktreeContent(path)
	if worktreeContentErr != nil {
		return mergeConflictFile{}, worktreeContentErr
	}
	_, oursPresent := stages[2]
	_, basePresent := stages[1]
	_, theirsPresent := stages[3]
	if oursPresent && theirsPresent && containsConflictMarker(worktreeContent) {
		if diff3Err := service.renderDiff3ConflictRegions(ctx, path); diff3Err != nil {
			return mergeConflictFile{}, diff3Err
		}
		worktreeContent, worktreeContentErr = service.conflictedWorktreeContent(path)
		if worktreeContentErr != nil {
			return mergeConflictFile{}, worktreeContentErr
		}
	}
	return mergeConflictFile{
		Path:            path,
		Base:            base,
		Ours:            ours,
		OursPresent:     oursPresent,
		BasePresent:     basePresent,
		TheirsPresent:   theirsPresent,
		Theirs:          theirs,
		WorktreeContent: worktreeContent,
	}, nil
}

func (service mergeConflictResolutionService) renderDiff3ConflictRegions(ctx context.Context, path string) error {
	if checkoutErr := service.executeGitForPath(ctx, path, gitCheckoutSubcommandConstant, gitCheckoutConflictDiff3FlagConstant); checkoutErr != nil {
		return fmt.Errorf(mergeConflictResolutionDiff3Template, path, checkoutErr)
	}
	return nil
}

func (service mergeConflictResolutionService) conflictedWorktreeContent(path string) (string, error) {
	worktreePath, pathErr := mergeConflictResolutionFilesystemPath(service.repositoryPath, path)
	if pathErr != nil {
		return "", pathErr
	}
	content, readErr := os.ReadFile(worktreePath)
	if readErr == nil {
		return string(content), nil
	}
	if os.IsNotExist(readErr) {
		return "", nil
	}
	return "", fmt.Errorf(mergeConflictResolutionWorktreeReadTemplate, path, readErr)
}

func (service mergeConflictResolutionService) conflictStages(ctx context.Context, path string) (map[int]struct{}, error) {
	result, executionErr := service.executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:            []string{gitLsFilesSubcommandConstant, gitLsFilesUnmergedFlagConstant, gitPathspecSeparatorConstant, path},
		WorkingDirectory:     service.repositoryPath,
		EnvironmentVariables: map[string]string{gitLiteralPathspecsEnvironment: "1"},
	})
	if executionErr != nil {
		return nil, fmt.Errorf(mergeConflictResolutionStageInspectTemplate, path, executionErr)
	}

	stages := map[int]struct{}{}
	for _, line := range strings.Split(result.StandardOutput, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		stage, stageErr := strconv.Atoi(fields[2])
		if stageErr != nil {
			return nil, fmt.Errorf("parse conflict stage for %s: %w", path, stageErr)
		}
		stages[stage] = struct{}{}
	}
	return stages, nil
}

func (service mergeConflictResolutionService) conflictStageContent(ctx context.Context, path string, stages map[int]struct{}, stage int) (string, error) {
	if _, exists := stages[stage]; !exists {
		return mergeConflictResolutionAbsentStage, nil
	}
	stageReference := fmt.Sprintf(":%d:%s", stage, path)
	result, executionErr := service.executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:            []string{gitShowSubcommandConstant, stageReference},
		WorkingDirectory:     service.repositoryPath,
		EnvironmentVariables: map[string]string{gitLiteralPathspecsEnvironment: "1"},
	})
	if executionErr != nil {
		return "", fmt.Errorf(mergeConflictResolutionStageReadTemplate, path, stage, executionErr)
	}
	return result.StandardOutput, nil
}

func (service mergeConflictResolutionService) resolveConflictFile(ctx context.Context, clientProvider mergeConflictResolutionClientProvider, options mergeConflictResolutionOptions, conflictFile mergeConflictFile, timeout time.Duration) (mergeConflictFileResolution, error) {
	// A single stage, or a base with neither side, can belong to linked rename paths.
	// Path-local content comparisons cannot establish their resolution.
	if (!conflictFile.BasePresent && (!conflictFile.OursPresent || !conflictFile.TheirsPresent)) ||
		(!conflictFile.OursPresent && !conflictFile.TheirsPresent) {
		return mergeConflictFileResolution{}, fmt.Errorf("%w: %s", errMergeLinkedPaths, conflictFile.Path)
	}
	if !mergeConflictFileIsText(conflictFile) {
		return mergeConflictFileResolution{}, fmt.Errorf(mergeConflictBinaryError, conflictFile.Path)
	}
	// Git renders conflict regions only from two sides. Text from one side can
	// contain a marker example, which is not a conflict region.
	if !conflictFile.OursPresent || !conflictFile.TheirsPresent {
		return service.resolveMarkerFreeConflictFile(ctx, clientProvider, options, conflictFile, timeout)
	}
	normalizedFile, cleanMerge, collisionErr := service.resolveIssueIdentifierCollisions(ctx, conflictFile)
	if collisionErr != nil {
		return mergeConflictFileResolution{}, collisionErr
	}
	conflictFile = normalizedFile
	if cleanMerge {
		return mergeConflictFileResolution{Content: conflictFile.WorktreeContent, Renumbered: conflictFile.Renumbered}, nil
	}
	for _, source := range []string{conflictFile.Base, conflictFile.Ours, conflictFile.Theirs} {
		if strings.HasPrefix(source, mergeConflictStartMarker) || strings.Contains(source, "\n"+mergeConflictStartMarker) {
			return mergeConflictFileResolution{}, fmt.Errorf(mergeConflictMarkerTextError, conflictFile.Path)
		}
	}
	document, parseErr := parseMergeConflictDocument(conflictFile.WorktreeContent)
	if parseErr != nil {
		return mergeConflictFileResolution{}, fmt.Errorf(mergeConflictResolutionStructureTemplate+": %w", conflictFile.Path, parseErr)
	}
	if len(document.ConflictRegions) == 0 {
		return service.resolveMarkerFreeConflictFile(ctx, clientProvider, options, conflictFile, timeout)
	}

	resolvedRegions := make([]string, 0, len(document.ConflictRegions))
	for _, region := range document.ConflictRegions {
		switch {
		case region.Ours == region.Theirs:
			resolvedRegions = append(resolvedRegions, region.Ours)
			continue
		case region.BasePresent && region.Ours == region.Base:
			resolvedRegions = append(resolvedRegions, region.Theirs)
			continue
		case region.BasePresent && region.Theirs == region.Base:
			resolvedRegions = append(resolvedRegions, region.Ours)
			continue
		}
		client, clientErr := clientProvider()
		if clientErr != nil {
			return mergeConflictFileResolution{}, clientErr
		}
		resolvedRegion, resolutionErr := service.resolvePlannedConflictRegion(ctx, client, options, conflictFile, document, resolvedRegions, timeout)
		if resolutionErr != nil {
			return mergeConflictFileResolution{}, resolutionErr
		}
		resolvedRegions = append(resolvedRegions, resolvedRegion)
	}

	resolution := mergeConflictFileResolution{Content: document.resolve(resolvedRegions), Renumbered: conflictFile.Renumbered}
	service.report(
		shared.EventLevelInfo,
		shared.EventCodeAIMergeResolution,
		fmt.Sprintf("validated all conflict regions for %s; staging", conflictFile.Path),
		map[string]string{
			"path":    conflictFile.Path,
			"regions": strconv.Itoa(len(document.ConflictRegions)),
		},
	)
	return resolution, nil
}

func (service mergeConflictResolutionService) reportSemanticAuditApproved(path string, regionIndex int, regionCount int, attempt int) {
	service.report(
		shared.EventLevelInfo,
		shared.EventCodeAIMergeValidation,
		fmt.Sprintf(
			"semantic audit approved %s conflict region %d/%d on attempt %d/%d",
			path,
			regionIndex+1,
			regionCount,
			attempt,
			mergeConflictResolutionMaxSemanticAttempts,
		),
		map[string]string{
			"path":    path,
			"region":  strconv.Itoa(regionIndex + 1),
			"attempt": strconv.Itoa(attempt),
		},
	)
}

func (service mergeConflictResolutionService) reportSemanticProviderRoundFailed(path string, regionIndex int, regionCount int, attempt int, strategy string, providerRoundErr error) {
	service.report(
		shared.EventLevelWarn,
		shared.EventCodeAIMergeResolution,
		fmt.Sprintf(
			"%s provider round failed for %s conflict region %d/%d on attempt %d/%d; stopping semantic repair: %s",
			strategy,
			path,
			regionIndex+1,
			regionCount,
			attempt,
			mergeConflictResolutionMaxSemanticAttempts,
			strings.ReplaceAll(strings.TrimSpace(providerRoundErr.Error()), "\n", "; "),
		),
		map[string]string{
			"path":     path,
			"region":   strconv.Itoa(regionIndex + 1),
			"attempt":  strconv.Itoa(attempt),
			"strategy": strategy,
			"reason":   providerRoundErr.Error(),
		},
	)
}

func (service mergeConflictResolutionService) reportSemanticAttemptRejected(path string, regionIndex int, regionCount int, attempt int, strategy string, reason string, candidateAvailable bool) {
	nextAction := "requesting validation-guided repair"
	if candidateAvailable {
		nextAction = "retrying semantic audit"
	}
	if attempt == mergeConflictResolutionMaxSemanticAttempts {
		nextAction = "all semantic attempts exhausted"
	}
	service.report(
		shared.EventLevelWarn,
		shared.EventCodeAIMergeValidation,
		fmt.Sprintf(
			"%s attempt %d/%d rejected for %s conflict region %d/%d: %s; %s",
			strategy,
			attempt,
			mergeConflictResolutionMaxSemanticAttempts,
			path,
			regionIndex+1,
			regionCount,
			strings.ReplaceAll(strings.TrimSpace(reason), "\n", "; "),
			nextAction,
		),
		map[string]string{
			"path":     path,
			"region":   strconv.Itoa(regionIndex + 1),
			"attempt":  strconv.Itoa(attempt),
			"strategy": strategy,
			"reason":   reason,
		},
	)
}

func (service mergeConflictResolutionService) requestMergeConflictResolution(ctx context.Context, client llm.ChatClient, request llm.ChatRequest, subject string, path string, timeout time.Duration) (string, error) {
	requestContext, cancelRequest := context.WithTimeoutCause(ctx, timeout, errMergeConflictResolutionDeadline)
	defer cancelRequest()
	deadline := time.Now().Add(timeout)
	service.report(
		shared.EventLevelInfo,
		shared.EventCodeAIMergeResolution,
		fmt.Sprintf("resolving %s with AI (attempt deadline %s)", subject, timeout),
		map[string]string{
			"path":      path,
			"timeout":   timeout.String(),
			"remaining": mergeConflictResolutionRemaining(deadline),
		},
	)
	stopProgress := service.startMergeConflictResolutionProgress(requestContext, subject, deadline)
	response, responseErr := client.Chat(requestContext, request)
	stopProgress()
	if responseErr != nil {
		if errors.Is(context.Cause(requestContext), errMergeConflictResolutionDeadline) {
			return "", fmt.Errorf(mergeConflictResolutionTimeoutTemplate+": %w", timeout, responseErr)
		}
		if ctx.Err() != nil {
			return "", fmt.Errorf(mergeConflictResolutionCanceledMessage+": %w", responseErr)
		}
		return "", responseErr
	}
	return response, nil
}

func (service mergeConflictResolutionService) startMergeConflictResolutionProgress(ctx context.Context, path string, deadline time.Time) func() {
	if service.reporter == nil {
		return func() {}
	}

	remaining := time.Until(deadline)
	interval := mergeConflictResolutionProgressInterval(remaining)
	if interval <= 0 {
		return func() {}
	}

	startedAt := time.Now()
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				remainingDuration := time.Until(deadline)
				if remainingDuration <= 0 {
					return
				}
				service.report(
					shared.EventLevelInfo,
					shared.EventCodeAIMergeResolution,
					fmt.Sprintf("still resolving %s with AI (%s elapsed; %s remaining)", path, mergeConflictResolutionElapsed(startedAt), mergeConflictResolutionRemaining(deadline)),
					map[string]string{
						"path":      path,
						"elapsed":   mergeConflictResolutionElapsed(startedAt),
						"remaining": mergeConflictResolutionRemaining(deadline),
					},
				)
			}
		}
	}()

	return func() {
		close(done)
		<-stopped
	}
}

func mergeConflictResolutionProgressInterval(remaining time.Duration) time.Duration {
	if remaining <= 0 {
		return 0
	}
	interval := mergeConflictResolutionProgressMaximum
	if halfRemaining := remaining / 2; halfRemaining < interval {
		interval = halfRemaining
	}
	if interval < time.Second {
		interval = time.Second
	}
	return interval
}

func mergeConflictResolutionRemaining(deadline time.Time) string {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return "0s"
	}
	if remaining < time.Second {
		return "<1s"
	}
	return remaining.Round(time.Second).String()
}

func mergeConflictResolutionElapsed(startedAt time.Time) string {
	elapsed := time.Since(startedAt)
	if elapsed < time.Second {
		return "<1s"
	}
	return elapsed.Round(time.Second).String()
}

func mergeConflictResolutionSemanticAttemptTimeout(options worktreeAdoptionCommitMessageOptions, connectionTimeout time.Duration) time.Duration {
	if options.Client != nil {
		return connectionTimeout
	}
	connectionCount := 0
	if strings.TrimSpace(options.ConnectionProfiles.OpenAI.Credential) != "" {
		connectionCount++
	}
	if strings.TrimSpace(options.ConnectionProfiles.LLMProxy.Credential) != "" {
		connectionCount++
	}
	if connectionCount == 0 {
		connectionCount = 1
	}
	return time.Duration(connectionCount) * connectionTimeout
}

// executeGitForPath selects one exact path, including a path with pattern characters.
func (service mergeConflictResolutionService) executeGitForPath(ctx context.Context, path string, arguments ...string) error {
	return executeGitDetails(ctx, service.executor, execshell.CommandDetails{
		Arguments:            append(arguments, gitPathspecSeparatorConstant, path),
		WorkingDirectory:     service.repositoryPath,
		EnvironmentVariables: map[string]string{gitLiteralPathspecsEnvironment: "1"},
	})
}

func (service mergeConflictResolutionService) writeResolvedFile(path string, content string) error {
	resolvedPath, pathErr := mergeConflictResolutionFilesystemPath(service.repositoryPath, path)
	if pathErr != nil {
		return pathErr
	}
	if writeErr := os.WriteFile(resolvedPath, []byte(content), 0o644); writeErr != nil {
		return fmt.Errorf(mergeConflictResolutionWriteTemplate, path, writeErr)
	}
	return nil
}

func (service mergeConflictResolutionService) stageResolvedFile(ctx context.Context, path string) error {
	if stageErr := service.executeGitForPath(ctx, path, gitAddSubcommandConstant); stageErr != nil {
		return fmt.Errorf(mergeConflictResolutionStageTemplate, path, stageErr)
	}
	return nil
}

func (service mergeConflictResolutionService) stageDeletedFile(ctx context.Context, path string) error {
	if _, pathErr := mergeConflictResolutionFilesystemPath(service.repositoryPath, path); pathErr != nil {
		return pathErr
	}
	if deleteErr := service.executeGitForPath(ctx, path, gitRmSubcommandConstant, gitRmForceFlagConstant); deleteErr != nil {
		return fmt.Errorf(mergeConflictResolutionDeleteTemplate, path, deleteErr)
	}
	return nil
}

func mergeConflictResolutionFilesystemPath(repositoryPath string, path string) (string, error) {
	cleanPath := filepath.Clean(path)
	if cleanPath == "." || cleanPath == string(filepath.Separator) || cleanPath == ".." || filepath.IsAbs(cleanPath) || strings.HasPrefix(cleanPath, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf(mergeConflictResolutionPathTemplate, path)
	}
	return filepath.Join(repositoryPath, cleanPath), nil
}

func containsConflictMarker(value string) bool {
	for _, line := range strings.Split(value, "\n") {
		if strings.HasPrefix(line, "<<<<<<<") || strings.HasPrefix(line, "=======") || strings.HasPrefix(line, ">>>>>>>") {
			return true
		}
	}
	return false
}

func parseMergeConflictDocument(content string) (mergeConflictDocument, error) {
	document := mergeConflictDocument{}
	var nonConflictingRegion strings.Builder
	var oursRegion strings.Builder
	var baseRegion strings.Builder
	var theirsRegion strings.Builder
	state := mergeConflictMarkerStateOutside
	basePresent := false

	for _, line := range mergeConflictLines(content) {
		switch state {
		case mergeConflictMarkerStateOutside:
			switch {
			case mergeConflictLineHasPrefix(line, "<<<<<<<"):
				document.NonConflictingRegions = append(document.NonConflictingRegions, nonConflictingRegion.String())
				nonConflictingRegion.Reset()
				oursRegion.Reset()
				baseRegion.Reset()
				theirsRegion.Reset()
				basePresent = false
				state = mergeConflictMarkerStateOurs
			case mergeConflictLineHasPrefix(line, "|||||||"), mergeConflictLineHasPrefix(line, "======="), mergeConflictLineHasPrefix(line, ">>>>>>>"):
				return mergeConflictDocument{}, errors.New("unexpected conflict marker outside conflict region")
			default:
				nonConflictingRegion.WriteString(line)
			}
		case mergeConflictMarkerStateOurs:
			switch {
			case mergeConflictLineHasPrefix(line, "|||||||"):
				basePresent = true
				state = mergeConflictMarkerStateBase
			case mergeConflictLineHasPrefix(line, "======="):
				state = mergeConflictMarkerStateTheirs
			case mergeConflictLineHasPrefix(line, "<<<<<<<"), mergeConflictLineHasPrefix(line, ">>>>>>>"):
				return mergeConflictDocument{}, errors.New("invalid ours conflict marker sequence")
			default:
				oursRegion.WriteString(line)
			}
		case mergeConflictMarkerStateBase:
			switch {
			case mergeConflictLineHasPrefix(line, "======="):
				state = mergeConflictMarkerStateTheirs
			case mergeConflictLineHasPrefix(line, "<<<<<<<"), mergeConflictLineHasPrefix(line, "|||||||"), mergeConflictLineHasPrefix(line, ">>>>>>>"):
				return mergeConflictDocument{}, errors.New("invalid base conflict marker sequence")
			default:
				baseRegion.WriteString(line)
			}
		case mergeConflictMarkerStateTheirs:
			switch {
			case mergeConflictLineHasPrefix(line, ">>>>>>>"):
				document.ConflictRegions = append(document.ConflictRegions, mergeConflictRegion{
					Ours:        oursRegion.String(),
					Base:        baseRegion.String(),
					BasePresent: basePresent,
					Theirs:      theirsRegion.String(),
				})
				state = mergeConflictMarkerStateOutside
			case mergeConflictLineHasPrefix(line, "<<<<<<<"), mergeConflictLineHasPrefix(line, "|||||||"), mergeConflictLineHasPrefix(line, "======="):
				return mergeConflictDocument{}, errors.New("invalid theirs conflict marker sequence")
			default:
				theirsRegion.WriteString(line)
			}
		}
	}

	if state != mergeConflictMarkerStateOutside {
		return mergeConflictDocument{}, errors.New("unterminated conflict marker sequence")
	}
	if len(document.ConflictRegions) == 0 {
		return mergeConflictDocument{}, nil
	}
	document.NonConflictingRegions = append(document.NonConflictingRegions, nonConflictingRegion.String())
	return document, nil
}

func (document mergeConflictDocument) resolve(resolvedRegions []string) string {
	var resolvedDocument strings.Builder
	for regionIndex := range document.ConflictRegions {
		resolvedDocument.WriteString(document.NonConflictingRegions[regionIndex])
		resolvedDocument.WriteString(resolvedRegions[regionIndex])
	}
	resolvedDocument.WriteString(document.NonConflictingRegions[len(document.NonConflictingRegions)-1])
	return resolvedDocument.String()
}

func mergeConflictLines(content string) []string {
	if content == "" {
		return nil
	}
	lines := make([]string, 0, strings.Count(content, "\n")+1)
	lineStart := 0
	for characterIndex := range content {
		if content[characterIndex] != '\n' {
			continue
		}
		lines = append(lines, content[lineStart:characterIndex+1])
		lineStart = characterIndex + 1
	}
	if lineStart < len(content) {
		lines = append(lines, content[lineStart:])
	}
	return lines
}

func mergeConflictLineHasPrefix(line string, prefix string) bool {
	lineWithoutTerminator := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	return strings.HasPrefix(lineWithoutTerminator, prefix)
}
