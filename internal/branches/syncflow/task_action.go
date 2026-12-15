package syncflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/tyemirov/gix/internal/branches/refresh"
	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/githubcli"
	"github.com/tyemirov/gix/internal/gitrepo"
	"github.com/tyemirov/gix/internal/repos/shared"
	"github.com/tyemirov/gix/internal/repos/worktree"
	"github.com/tyemirov/gix/internal/workflow"
)

const (
	taskTypeBranchSync                = "branch.sync"
	taskTypeBranchSwitch              = "branch.switch"
	taskOptionBranchName              = "branch"
	taskOptionBranchRemote            = "remote"
	taskOptionBranchCreate            = "create_if_missing"
	taskOptionConfiguredDefaultBranch = "default_branch"
	taskOptionObsoleteBaseBranch      = "base_branch"
	taskOptionRefreshEnabled          = "refresh"
	taskOptionRequireClean            = "require_clean"
	taskOptionStashChanges            = "stash"
	taskOptionCommitChanges           = "commit"
	taskOptionWorktreeCommitMessage   = "worktree_commit_message"
	taskOptionObsoletePullRequestMode = "require_pull_request"
	taskOptionPullRequestTitle        = "title"
	taskOptionPullRequestBody         = "body"

	branchResolutionSourceExplicit      = "explicit"
	branchResolutionSourceRemoteDefault = "remote_default"
	branchResolutionSourceConfigured    = "configured_default"

	syncCurrentBranchSource                      = "current"
	branchRefreshMessageTemplate                 = "REFRESHED: %s (%s)\n"
	branchStrictSyncMessageTemplate              = "SYNCED: %s (%s)\n"
	refreshMissingRepositoryManagerMessage       = "branch refresh requires repository manager"
	gitStashSubcommandConstant                   = "stash"
	gitStashPushSubcommandConstant               = "push"
	gitStashIncludeUntrackedFlagConstant         = "--include-untracked"
	gitStashPopSubcommandConstant                = "pop"
	gitMergeSubcommandConstant                   = "merge"
	gitMergeNoEditFlagConstant                   = "--no-edit"
	gitMergeFastForwardOnlyFlagConstant          = "--ff-only"
	gitMergeTreeSubcommandConstant               = "merge-tree"
	gitMergeTreeWriteTreeFlagConstant            = "--write-tree"
	gitMergeTreeNoMessagesFlagConstant           = "--no-messages"
	gitTreePeelSuffixConstant                    = "^{tree}"
	gitRemoteGetURLSubcommandConstant            = "get-url"
	gitResetSubcommandConstant                   = "reset"
	gitResetHardFlagConstant                     = "--hard"
	gitPushSubcommandConstant                    = "push"
	gitPushSetUpstreamFlagConstant               = "-u"
	gitRevListSubcommandConstant                 = "rev-list"
	gitRevListCountFlagConstant                  = "--count"
	gitAddSubcommandConstant                     = "add"
	gitAddForceFlagConstant                      = "--force"
	gitAddAllFlagConstant                        = "--all"
	gitCommitSubcommandConstant                  = "commit"
	gitCommitMessageFlagConstant                 = "-m"
	gitMergeBaseSubcommandConstant               = "merge-base"
	gitMergeBaseIsAncestorFlagConstant           = "--is-ancestor"
	gitFetchNoTagsFlagConstant                   = "--no-tags"
	gitFetchHeadReferenceConstant                = "FETCH_HEAD"
	gitLSRemoteSubcommandConstant                = "ls-remote"
	gitFetchRemoteBranchRefspecTemplateConstant  = "+refs/heads/%s:refs/remotes/%s/%s"
	gitPullRequestHeadReferenceTemplateConstant  = "refs/pull/%d/head"
	gitSwitchTrackFlagConstant                   = "--track"
	gitConfigCountEnvironmentConstant            = "GIT_CONFIG_COUNT"
	gitConfigKeyEnvironmentTemplateConstant      = "GIT_CONFIG_KEY_%d"
	gitConfigValueEnvironmentTemplateConstant    = "GIT_CONFIG_VALUE_%d"
	gitRemoteFetchConfigTemplateConstant         = "remote.%s.fetch"
	gitSwitchNoGuessFlagConstant                 = "--no-guess"
	stashTrackedChangesFailureTemplateConstant   = "failed to stash tracked changes before switching: %w"
	restoreStashedChangesFailureTemplateConstant = "failed to restore stashed changes after switching: %w"
	stashExecutorMissingMessageConstant          = "git executor required to manage stash operations"
	strictSyncMissingGitHubClientMessage         = "strict sync requires GitHub CLI access to verify pull requests"
	strictSyncMissingRepositoryMessage           = "strict sync requires a GitHub repository remote"
	strictSyncMissingDefaultBranchMessage        = "strict sync requires a repository default branch"
	strictSyncDefaultBranchFetchTemplate         = "fetch default branch %q from remote %q: %w"
	strictSyncObsoleteOptionTemplate             = "branch.sync option %q is obsolete; remove it"
	strictSyncDirtyWorktreeTemplate              = "worktree is dirty; remove --require-clean or use --stash before syncing"
	strictSyncMissingPullRequestTemplate         = "branch %q does not have an open pull request"
	strictSyncMissingPullRequestBaseTemplate     = "open pull request for branch %q did not report a base branch"
	strictSyncMissingPullRequestHeadOIDTemplate  = "merged pull request for branch %q did not report a head commit"
	strictSyncEmptyReferenceCommitTemplate       = "reference %q did not resolve to a commit"
	strictSyncMergedPullRequestPromptTemplate    = "Pull request for branch %q into %s is already merged. Sync %s instead? [a/N/y] "
	strictSyncConflictTemplate                   = "merge from %s into %s stopped with conflicts; resolve them before pushing"
	strictSyncFastForwardTemplate                = "fast-forward from %s/%s into %s stopped; commit, stash, or clean local changes before syncing"
)

func init() {
	workflow.RegisterTaskAction(taskTypeBranchSync, handleBranchSyncAction)
	workflow.RegisterTaskAction(taskTypeBranchSwitch, handleBranchSwitchAction)
}

func handleBranchSyncAction(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, parameters map[string]any) error {
	if environment == nil || repository == nil {
		return errors.New("branch.sync requires a repository and execution environment")
	}
	for _, key := range []string{taskOptionObsoleteBaseBranch, taskOptionObsoletePullRequestMode, taskOptionBranchCreate, taskOptionRefreshEnabled, "capture", "restore"} {
		if _, exists := parameters[key]; exists {
			return fmt.Errorf(strictSyncObsoleteOptionTemplate, key)
		}
	}
	branchName, branchErr := stringOption(parameters, taskOptionBranchName)
	if branchErr != nil {
		return branchErr
	}
	source := branchResolutionSourceExplicit
	if branchName == "" {
		if environment.RepositoryManager == nil {
			return errors.New(refreshMissingRepositoryManagerMessage)
		}
		currentBranch, currentBranchErr := environment.RepositoryManager.GetCurrentBranch(ctx, repository.Path)
		if currentBranchErr != nil {
			return fmt.Errorf("select current sync branch in %s: %w", repository.Path, currentBranchErr)
		}
		if currentBranch != gitHeadReferenceConstant {
			branchName = currentBranch
			source = syncCurrentBranchSource
		}
	}
	if branchName == "" {
		configuredBranch, configuredBranchErr := stringOption(parameters, taskOptionConfiguredDefaultBranch)
		if configuredBranchErr != nil {
			return configuredBranchErr
		}
		branchName, source = configuredBranch, branchResolutionSourceConfigured
	}
	if branchName == "" {
		return errors.New(missingBranchMessageConstant)
	}
	remoteName, remoteErr := stringOption(parameters, taskOptionBranchRemote)
	if remoteErr != nil {
		return remoteErr
	}
	stash, stashErr := boolOption(parameters, taskOptionStashChanges)
	commit, commitErr := boolOption(parameters, taskOptionCommitChanges)
	requireClean, cleanErr := boolOption(parameters, taskOptionRequireClean)
	if err := errors.Join(stashErr, commitErr, cleanErr); err != nil {
		return err
	}
	if stash && commit {
		return errors.New(conflictingRecoveryFlagsMessageConstant)
	}
	commitMessages, messagesErr := worktreeAdoptionCommitMessageOptionsFromParameters(parameters)
	if messagesErr != nil {
		return messagesErr
	}
	pullRequest, pullRequestErr := strictSyncPullRequestMetadataFromParameters(parameters)
	if pullRequestErr != nil {
		return pullRequestErr
	}
	return handleStrictSyncAction(ctx, environment, repository, strictSyncOptions{
		BranchName: branchName, RemoteName: remoteName, RequireClean: requireClean,
		StashChanges: stash, CommitChanges: commit, CommitMessages: commitMessages,
		PullRequest: pullRequest, ResolutionSource: source,
	})
}

func handleBranchSwitchAction(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, parameters map[string]any) (err error) {
	if environment == nil || repository == nil {
		return errors.New("branch.switch requires a repository and execution environment")
	}

	stashRestorationEnabled := false
	stashPushCount := 0
	defer func() {
		if !stashRestorationEnabled {
			return
		}
		if environment == nil || environment.GitExecutor == nil {
			err = errors.Join(err, errors.New(stashExecutorMissingMessageConstant))
			return
		}
		if restoreErr := restoreStashedChanges(ctx, environment.GitExecutor, repository.Path, stashPushCount); restoreErr != nil {
			err = errors.Join(err, restoreErr)
		}
	}()

	captureSpec, captureErr := workflow.ParseBranchCaptureSpec(parameters)
	if captureErr != nil {
		return captureErr
	}
	restoreSpec, restoreErr := workflow.ParseBranchRestoreSpec(parameters)
	if restoreErr != nil {
		return restoreErr
	}
	if captureSpec != nil && restoreSpec != nil {
		return errors.New("branch.switch cannot capture and restore simultaneously")
	}

	if restoreSpec != nil {
		return performBranchRestore(ctx, environment, repository, restoreSpec)
	}

	branchName, branchErr := stringOption(parameters, taskOptionBranchName)
	if branchErr != nil {
		return branchErr
	}
	configuredFallbackBranch, fallbackErr := optionalStringOption(parameters, taskOptionConfiguredDefaultBranch)
	if fallbackErr != nil {
		return fallbackErr
	}

	remoteName, remoteErr := optionalStringOption(parameters, taskOptionBranchRemote)
	if remoteErr != nil {
		return remoteErr
	}

	refreshRequested, refreshErr := boolOptionDefault(parameters, taskOptionRefreshEnabled, false)
	if refreshErr != nil {
		return refreshErr
	}
	stashChanges, stashErr := boolOption(parameters, taskOptionStashChanges)
	if stashErr != nil {
		return stashErr
	}
	commitChanges, commitErr := boolOption(parameters, taskOptionCommitChanges)
	if commitErr != nil {
		return commitErr
	}
	requireClean, requireCleanErr := boolOptionDefault(parameters, taskOptionRequireClean, false)
	if requireCleanErr != nil {
		return requireCleanErr
	}
	if stashChanges && commitChanges {
		return errors.New(conflictingRecoveryFlagsMessageConstant)
	}
	if stashChanges || commitChanges {
		refreshRequested = true
	}
	if stashChanges {
		if environment.GitExecutor == nil {
			return errors.New(stashExecutorMissingMessageConstant)
		}
		stashRestorationEnabled = true
	}

	createIfMissing, createErr := boolOption(parameters, taskOptionBranchCreate)
	if createErr != nil {
		return createErr
	}

	resolvedBranchName := strings.TrimSpace(branchName)
	resolutionSource := branchResolutionSourceExplicit

	if len(resolvedBranchName) == 0 {
		remoteDefault := strings.TrimSpace(repository.Inspection.RemoteDefaultBranch)
		if len(remoteDefault) > 0 {
			resolvedBranchName = remoteDefault
			resolutionSource = branchResolutionSourceRemoteDefault
		}
	}

	if len(resolvedBranchName) == 0 {
		configuredDefault := strings.TrimSpace(configuredFallbackBranch)
		if len(configuredDefault) > 0 {
			resolvedBranchName = configuredDefault
			resolutionSource = branchResolutionSourceConfigured
		}
	}

	if len(resolvedBranchName) == 0 {
		return errors.New(missingBranchMessageConstant)
	}

	var trackedStatus []string
	var untrackedStatus []string
	if environment.RepositoryManager != nil {
		statusEntries, statusErr := environment.RepositoryManager.WorktreeStatus(ctx, repository.Path)
		if statusErr != nil {
			return statusErr
		}
		trackedStatus, untrackedStatus = worktree.SplitStatusEntries(statusEntries, nil)
	}
	refreshSkippedDetails := map[string]string{}
	refreshSkipped := false
	if refreshRequested && requireClean && !stashChanges && !commitChanges {
		if environment.RepositoryManager == nil {
			return errors.New(refreshMissingRepositoryManagerMessage)
		}
		if len(trackedStatus) > 0 {
			refreshRequested = false
			refreshSkipped = true
			refreshSkippedDetails["branch"] = resolvedBranchName
			refreshSkippedDetails["status"] = strings.Join(trackedStatus, ", ")
		}
	}

	if refreshRequested && len(untrackedStatus) > 0 {
		untrackedSummary := summarizeStatusEntries(untrackedStatus)
		message := "untracked files present; refresh will continue"
		if len(untrackedSummary) > 0 {
			message = fmt.Sprintf("%s [%s]", message, untrackedSummary)
		}
		details := map[string]string{"status": strings.Join(untrackedStatus, ", ")}
		if len(untrackedSummary) > 0 {
			details["paths"] = untrackedSummary
		}
		environment.ReportRepositoryEvent(
			repository,
			shared.EventLevelWarn,
			shared.EventCodeRepoDirty,
			message,
			details,
		)
	}

	if refreshSkipped && len(untrackedStatus) > 0 {
		refreshSkippedDetails["untracked"] = strings.Join(untrackedStatus, ", ")
	}

	if stashChanges && len(trackedStatus) > 0 {
		if err := stashTrackedChanges(ctx, environment.GitExecutor, repository.Path); err != nil {
			return err
		}
		stashPushCount++
	}

	if captureSpec != nil {
		if err := captureBranchState(ctx, environment, repository, captureSpec); err != nil {
			return err
		}
	}

	service, serviceError := NewService(ServiceDependencies{
		GitExecutor: environment.GitExecutor,
		Logger:      environment.Logger,
	})
	if serviceError != nil {
		return serviceError
	}

	changeOptions := Options{
		RepositoryPath:  repository.Path,
		BranchName:      resolvedBranchName,
		RemoteName:      remoteName,
		CreateIfMissing: createIfMissing,
		pullMode:        pullModeForRefreshState(),
	}
	commitMessageOptions, commitMessageErr := worktreeAdoptionCommitMessageOptionsFromParameters(parameters)
	if commitMessageErr != nil {
		return commitMessageErr
	}
	var result Result
	changeError := newWorktreeAdoptionService(environment, repository).Change(ctx, worktreeAdoptionChangeOptions{
		BranchName:          resolvedBranchName,
		RemoteName:          remoteName,
		CommitMessages:      commitMessageOptions,
		PublishBeforeChange: true,
		Change: func() error {
			var serviceChangeErr error
			result, serviceChangeErr = service.Change(ctx, changeOptions)
			return serviceChangeErr
		},
	})
	if changeError != nil {
		return changeError
	}

	if refreshRequested {
		hasTracking, trackingErr := branchHasTrackingRemote(ctx, environment.GitExecutor, repository.Path, result.BranchName)
		if trackingErr != nil {
			return trackingErr
		}
		if !hasTracking {
			remoteNameCandidate := strings.TrimSpace(result.TrackingRemoteName)
			if len(remoteNameCandidate) > 0 {
				configured, configureErr := ensureTrackingRemote(ctx, environment.GitExecutor, repository.Path, remoteNameCandidate, result.BranchName)
				if configureErr != nil {
					return configureErr
				}
				if configured {
					hasTracking = true
				}
			}
			if !hasTracking {
				refreshRequested = false
				messageDetails := map[string]string{"branch": result.BranchName}
				if len(remoteNameCandidate) > 0 {
					messageDetails["remote_candidate"] = fmt.Sprintf("%s/%s", remoteNameCandidate, result.BranchName)
				}
				environment.ReportRepositoryEvent(
					repository,
					shared.EventLevelWarn,
					shared.EventCodeTaskSkip,
					"refresh skipped (no tracking remote)",
					messageDetails,
				)
			}
		}
	}

	if refreshSkipped {
		refreshSkippedDetails["branch"] = result.BranchName
		environment.ReportRepositoryEvent(
			repository,
			shared.EventLevelWarn,
			shared.EventCodeTaskSkip,
			"refresh skipped (dirty worktree)",
			refreshSkippedDetails,
		)
	}

	for _, warning := range result.Warnings {
		environment.ReportRepositoryEvent(
			repository,
			shared.EventLevelWarn,
			shared.EventCodeTaskSkip,
			warning,
			map[string]string{"warning": strings.ReplaceAll(strings.TrimSpace(warning), " ", "_")},
		)
	}

	message := fmt.Sprintf("→ %s", result.BranchName)
	details := map[string]string{
		"branch": result.BranchName,
		"source": resolutionSource,
	}
	details["refresh"] = fmt.Sprintf("%t", refreshRequested)
	if refreshRequested {
		details["require_clean"] = fmt.Sprintf("%t", requireClean)
		if stashChanges {
			details["stash"] = "true"
		}
		if commitChanges {
			details["commit"] = "true"
		}
	}
	created := result.BranchCreated
	if created {
		message += syncCreatedSuffixConstant
	}
	details["created"] = fmt.Sprintf("%t", created)

	environment.ReportRepositoryEvent(
		repository,
		shared.EventLevelInfo,
		shared.EventCodeRepoSwitched,
		message,
		details,
	)

	if refreshRequested {
		if environment.RepositoryManager == nil || environment.GitExecutor == nil {
			return errors.New(refreshMissingRepositoryManagerMessage)
		}
		service, serviceError := refresh.NewService(refresh.Dependencies{
			GitExecutor:       environment.GitExecutor,
			RepositoryManager: environment.RepositoryManager,
		})
		if serviceError != nil {
			return serviceError
		}

		_, refreshError := service.Refresh(ctx, refresh.Options{
			RepositoryPath: repository.Path,
			BranchName:     result.BranchName,
			RequireClean:   requireClean,
			StashChanges:   stashChanges,
			CommitChanges:  commitChanges,
		})
		if refreshError != nil {
			return refreshError
		}

		if environment.Output != nil {
			fmt.Fprintf(environment.Output, branchRefreshMessageTemplate, repository.Path, result.BranchName)
		}
	}

	return nil
}

type strictSyncOptions struct {
	BranchName       string
	RemoteName       string
	RequireClean     bool
	StashChanges     bool
	CommitChanges    bool
	CommitMessages   worktreeAdoptionCommitMessageOptions
	PullRequest      strictSyncPullRequestMetadata
	ResolutionSource string
}

func fetchStrictSyncRemoteDefaultBranch(ctx context.Context, executor shared.GitExecutor, repositoryPath string, remoteName string, branchName string) error {
	refspec := fmt.Sprintf(gitFetchRemoteBranchRefspecTemplateConstant, branchName, remoteName, branchName)
	if fetchErr := executeGit(ctx, executor, repositoryPath, []string{
		gitFetchSubcommandConstant,
		gitFetchNoTagsFlagConstant,
		remoteName,
		refspec,
	}); fetchErr != nil {
		return fmt.Errorf(strictSyncDefaultBranchFetchTemplate, branchName, remoteName, fetchErr)
	}
	return nil
}

type strictSyncCompletion struct {
	BranchName    string
	RepositoryURL string
	Publication   strictSyncReviewPublication
	Stashed       bool
}

func handleStrictSyncAction(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, options strictSyncOptions) (err error) {
	if environment == nil || repository == nil {
		return nil
	}
	if environment.GitExecutor == nil {
		return ErrGitExecutorNotConfigured
	}
	if environment.RepositoryManager == nil {
		return errors.New(refreshMissingRepositoryManagerMessage)
	}

	branchName := strings.TrimSpace(options.BranchName)
	remoteName := strings.TrimSpace(options.RemoteName)
	if remoteName == "" {
		remoteName = defaultRemoteNameConstant
	}

	plan, planErr := buildStrictSyncPlan(ctx, environment.GitExecutor, repository.Path, branchName)
	if planErr != nil {
		return planErr
	}
	startingBranch := plan.startingWorktree.BranchName
	if options.ResolutionSource == syncCurrentBranchSource && startingBranch != branchName {
		return fmt.Errorf("current sync branch in %s changed from %q to %q before preflight completed", repository.Path, branchName, startingBranch)
	}

	transaction, transactionErr := beginStrictSyncTransaction(ctx, environment, repository, plan)
	if transactionErr != nil {
		return transactionErr
	}
	ctx = withStrictSyncTransaction(ctx, transaction)
	var invocationStash *strictSyncStash
	defer func() {
		if err == nil {
			return
		}
		cleanupContext, cancelCleanup := context.WithTimeout(context.WithoutCancel(ctx), mergeConflictResolutionRollbackTimeout)
		defer cancelCleanup()
		errors.As(err, &transaction.stashConflict)
		if transaction.pushRejection != nil {
			if transaction.localFinalized && err == transaction.pushRejection {
				return
			}
			err = errors.Join(transaction.pushRejection, err, transaction.retainOriginalWork(cleanupContext))
			transaction.reportRejectedPushHandoff(cleanupContext, err)
			return
		}
		if transaction.published {
			finalizeErr := transaction.finalizeHandoff(cleanupContext)
			transaction.reportPublishedHandoff(cleanupContext, err)
			if finalizeErr != nil {
				err = errors.Join(err, finalizeErr)
			}
			return
		}
		if transaction.ownershipLoss != nil {
			transaction.reportOwnershipHandoff()
			return
		}
		// Only the last restoration can leave conflicts for the operator. The work
		// after an intermediate restoration did not run, so that failure rolls back.
		if transaction.completing && transaction.stashConflict != nil {
			finalizeErr := transaction.finalizeHandoff(cleanupContext)
			transaction.reportStashConflictHandoff(cleanupContext)
			if finalizeErr != nil {
				err = errors.Join(err, finalizeErr)
			}
			return
		}
		if _, rollbackErr := transaction.rollback(cleanupContext); rollbackErr != nil {
			transaction.reportHandoff(rollbackErr)
			err = errors.Join(err, rollbackErr)
		}
	}()

	statusEntries, statusErr := environment.RepositoryManager.WorktreeStatus(ctx, repository.Path)
	if statusErr != nil {
		return statusErr
	}
	statusEntries = filterIgnoredUntrackedSyncStatusEntries(statusEntries)
	trackedStatus, untrackedStatus := worktree.SplitStatusEntries(statusEntries, nil)
	dirty := len(trackedStatus) > 0 || len(untrackedStatus) > 0

	if dirty && options.RequireClean && !options.CommitChanges && !options.StashChanges {
		return errors.New(strictSyncDirtyWorktreeTemplate)
	}

	if fetchErr := executeGit(ctx, environment.GitExecutor, repository.Path, []string{gitFetchSubcommandConstant, gitFetchPruneFlagConstant, remoteName}); fetchErr != nil {
		return fmt.Errorf(gitFetchFailureTemplateConstant, fetchErr)
	}
	defaultBranch, defaultBranchErr := gitrepo.ResolveRemoteDefaultBranch(ctx, environment.GitExecutor, repository.Path, remoteName)
	if defaultBranchErr != nil {
		return defaultBranchErr
	}
	if defaultBranchFetchErr := fetchStrictSyncRemoteDefaultBranch(ctx, environment.GitExecutor, repository.Path, remoteName, defaultBranch); defaultBranchFetchErr != nil {
		return defaultBranchFetchErr
	}
	if dirty && syncStatusEntriesHaveConflicts(statusEntries) {
		return errors.New(strictSyncConflictWorktreeMessage)
	}
	remoteURL, remoteErr := environment.RepositoryManager.GetRemoteURL(ctx, repository.Path, remoteName)
	if remoteErr != nil {
		return fmt.Errorf("resolve repository for remote %q: %w", remoteName, remoteErr)
	}
	if branchName == defaultBranch {
		if reviewBaseErr := gitrepo.RemoveBranchReviewBase(ctx, environment.GitExecutor, repository.Path, branchName); reviewBaseErr != nil {
			return reviewBaseErr
		}
	} else if _, identifierErr := strictSyncGitHubIdentifier(remoteName, remoteURL); identifierErr != nil {
		return identifierErr
	}
	repositoryURL, linkErr := syncRepositoryURL(remoteURL, repository.Path)
	if linkErr != nil {
		return fmt.Errorf("resolve repository link for remote %q: %w", remoteName, linkErr)
	}
	reviewBaseBranch := defaultBranch
	stackPlan, stackPlanErr := planStrictSyncStack(ctx, environment, repository, strictSyncStackPlanningOptions{
		RemoteName:       remoteName,
		StartingBranch:   startingBranch,
		ChildBranch:      branchName,
		DefaultBranch:    defaultBranch,
		ResolutionSource: options.ResolutionSource,
		Dirty:            dirty,
		StashChanges:     options.StashChanges,
	})
	if stackPlanErr != nil {
		return stackPlanErr
	}
	if stackPlan != nil && stackPlan.ChildPullRequestMerged && dirty && !options.StashChanges {
		return fmt.Errorf(strictSyncStackedMergedDirtyTemplate, branchName)
	}
	parentPublished := true
	if stackPlan != nil {
		if !stackPlan.ChildPullRequestMerged && stackPlan.ParentBranch != defaultBranch {
			var parentIsolationStash *strictSyncStash
			if dirty {
				stash, stashErr := pushStrictSyncStash(ctx, environment.GitExecutor, repository.Path, strictSyncInvocationStashMessage)
				if stashErr != nil {
					return stashErr
				}
				transaction.ownStash(stash)
				parentIsolationStash = &stash
			}
			var parentErr error
			parentPublished, parentErr = ensureStrictSyncStackParent(ctx, environment, repository, strictSyncStackParentOptions{
				RemoteName:     remoteName,
				DefaultBranch:  defaultBranch,
				Plan:           *stackPlan,
				CommitMessages: options.CommitMessages,
			})
			if parentErr != nil {
				return parentErr
			}
			if switchErr := switchToLocalOrRemoteBranchWithAdoption(ctx, environment, repository, remoteName, startingBranch, options.CommitMessages); switchErr != nil {
				return switchErr
			}
			if parentIsolationStash != nil {
				if restoreErr := restoreOwnedStrictSyncStash(ctx, environment, repository, transaction, *parentIsolationStash, startingBranch, options.CommitMessages); restoreErr != nil {
					return restoreErr
				}
			}
		}
		if stackPlan.RecordReviewBase {
			if reviewBaseErr := recordStrictSyncStackReviewBase(ctx, environment.GitExecutor, repository.Path, *stackPlan); reviewBaseErr != nil {
				return reviewBaseErr
			}
		}
		reviewBaseBranch = stackPlan.ParentBranch
	}

	if dirty && options.StashChanges {
		stash, stashErr := pushStrictSyncStash(ctx, environment.GitExecutor, repository.Path, strictSyncInvocationStashMessage)
		if stashErr != nil {
			return stashErr
		}
		transaction.ownStash(stash)
		invocationStash = &stash
		dirty = false
	}

	if dirty && options.RequireClean && !options.CommitChanges {
		return errors.New(strictSyncDirtyWorktreeTemplate)
	}

	completion := strictSyncCompletion{
		BranchName:    branchName,
		RepositoryURL: repositoryURL,
		Stashed:       invocationStash != nil,
	}
	if branchName == defaultBranch && options.ResolutionSource != branchResolutionSourceExplicit {
		hasWork := dirty
		if !hasWork {
			var workErr error
			hasWork, workErr = branchHasCommitsBeyondBase(ctx, environment.GitExecutor, repository.Path, remoteName, defaultBranch, branchName)
			if workErr != nil {
				return workErr
			}
		}
		if !hasWork {
			syncErr := syncBaseBranch(ctx, environment, repository, remoteName, defaultBranch, options.CommitMessages)
			if syncErr != nil {
				return syncErr
			}
			return completeStrictSync(ctx, environment, repository, transaction, invocationStash, options, completion)
		}
		if _, identifierErr := strictSyncGitHubIdentifier(remoteName, remoteURL); identifierErr != nil {
			return identifierErr
		}
		var generatedBranch string
		var generatedErr error
		if dirty {
			generatedBranch, generatedErr = selectGeneratedSyncBranchName(ctx, environment, repository, remoteName, options.CommitMessages)
		} else {
			commitID, _, commitErr := strictSyncReferenceCommit(ctx, environment.GitExecutor, repository.Path, gitHeadReferenceConstant)
			if commitErr != nil {
				return commitErr
			}
			generatedBranch, generatedErr = selectSyncBranchName(ctx, environment, repository, remoteName, fmt.Sprintf(strictSyncGeneratedBranchPrefix+"/sync-%s", commitID))
		}
		if generatedErr != nil {
			return generatedErr
		}
		branchName = generatedBranch
		completion.BranchName = branchName
	}

	if !parentPublished && !dirty {
		if prepareErr := prepareStrictSyncBranchForDirtyWork(ctx, environment, repository, remoteName, reviewBaseBranch, branchName, strictSyncDirtyBranchStartCurrentCheckout, options.CommitMessages); prepareErr != nil {
			return prepareErr
		}
	}

	if dirty {
		commitBranchName := branchName
		commitToExplicitBaseBranch := commitBranchName == defaultBranch && strings.TrimSpace(options.ResolutionSource) == branchResolutionSourceExplicit
		if commitToExplicitBaseBranch {
			remoteReference := fmt.Sprintf("%s/%s", remoteName, defaultBranch)
			remoteExists, remoteExistsErr := remoteReferenceExists(ctx, environment.GitExecutor, repository.Path, remoteReference)
			if remoteExistsErr != nil {
				return remoteExistsErr
			}
			if !remoteExists {
				return fmt.Errorf("remote base branch %q does not exist", remoteReference)
			}
		}
		branchStartPoint := strictSyncDirtyBranchStartCurrentCheckout
		currentBranch := startingBranch
		targetLocalExists, targetLocalExistsErr := localBranchExists(ctx, environment.GitExecutor, repository.Path, commitBranchName)
		if targetLocalExistsErr != nil {
			return targetLocalExistsErr
		}
		targetRemoteExists, targetRemoteExistsErr := remoteReferenceExists(ctx, environment.GitExecutor, repository.Path, fmt.Sprintf("%s/%s", remoteName, commitBranchName))
		if targetRemoteExistsErr != nil {
			return targetRemoteExistsErr
		}
		switchFromDifferentBranch := currentBranch != "" && currentBranch != commitBranchName && (targetLocalExists || targetRemoteExists)
		var isolationStash *strictSyncStash
		if branchName == defaultBranch && currentBranch != defaultBranch {
			branchStartPoint = strictSyncDirtyBranchStartRemoteBase
		}
		if switchFromDifferentBranch {
			stash, stashErr := pushStrictSyncStash(ctx, environment.GitExecutor, repository.Path, strictSyncInvocationStashMessage)
			if stashErr != nil {
				return stashErr
			}
			transaction.ownStash(stash)
			isolationStash = &stash
		}
		if prepareErr := prepareStrictSyncBranchForDirtyWork(ctx, environment, repository, remoteName, reviewBaseBranch, commitBranchName, branchStartPoint, options.CommitMessages); prepareErr != nil {
			if stackPlan != nil && stackPlan.RecordReviewBase {
				prepareErr = errors.Join(prepareErr, removeStrictSyncStackReviewBaseWhenChildMissing(ctx, environment.GitExecutor, repository.Path, *stackPlan))
			}
			return prepareErr
		}
		if isolationStash != nil {
			if restoreErr := restoreOwnedStrictSyncStash(ctx, environment, repository, transaction, *isolationStash, commitBranchName, options.CommitMessages); restoreErr != nil {
				return restoreErr
			}
		}
		workStart, workStartErr := gitOutput(ctx, environment.GitExecutor, repository.Path, nil, gitRevParseSubcommandConstant, gitVerifyFlagConstant, gitHeadReferenceConstant+gitCommitPeelSuffixConstant)
		if workStartErr != nil {
			return fmt.Errorf(strictSyncDirtyCommitFailureTemplate, workStartErr)
		}
		_, commitErr := saveDirtyWorkClusters(ctx, environment.GitExecutor, repository.Path, statusEntries, options.CommitMessages)
		if commitErr != nil {
			return fmt.Errorf(strictSyncDirtyCommitFailureTemplate, commitErr)
		}
		if registerErr := transaction.editEvidence.registerWorkCommits(ctx, environment.GitExecutor, repository.Path, gitHeadReferenceConstant, strings.TrimSpace(workStart)); registerErr != nil {
			return fmt.Errorf(strictSyncDirtyCommitFailureTemplate, registerErr)
		}
		branchName = commitBranchName
		dirty = false
		if commitToExplicitBaseBranch {
			if mergeErr := mergeRemoteBranchIntoLocal(ctx, environment, repository, environment.GitExecutor, repository.Path, remoteName, branchName, options.CommitMessages); mergeErr != nil {
				return mergeErr
			}
			if _, pushErr := publishStrictSyncBranch(ctx, environment, repository, remoteName, branchName, []string{gitPushSubcommandConstant, remoteName, branchName}); pushErr != nil {
				return pushErr
			}
			return completeStrictSync(ctx, environment, repository, transaction, invocationStash, options, completion)
		}
	}

	if !parentPublished {
		if syncErr := syncDeferredChildLocally(ctx, environment, repository, remoteName, branchName, reviewBaseBranch, options.CommitMessages); syncErr != nil {
			return syncErr
		}
		return completeStrictSync(ctx, environment, repository, transaction, invocationStash, options, completion)
	}

	if branchName == defaultBranch {
		syncErr := syncBaseBranch(ctx, environment, repository, remoteName, defaultBranch, options.CommitMessages)
		if syncErr != nil {
			return syncErr
		}
		return completeStrictSync(ctx, environment, repository, transaction, invocationStash, options, completion)
	}

	pullRequestSyncResult, syncErr := syncPullRequestBranch(ctx, environment, repository, strictPullRequestBranchOptions{
		BranchName:             branchName,
		RemoteName:             remoteName,
		BaseBranch:             reviewBaseBranch,
		DefaultBranch:          defaultBranch,
		DirtyWorktree:          dirty,
		KnownMergedPullRequest: stackPlan != nil && stackPlan.ChildPullRequestMerged,
		CommitMessages:         options.CommitMessages,
		PullRequest:            options.PullRequest,
	})
	if syncErr != nil {
		return syncErr
	}
	if pullRequestSyncResult.SyncedBranch != "" {
		completion.BranchName = pullRequestSyncResult.SyncedBranch
	}
	completion.Publication = pullRequestSyncResult.Publication
	return completeStrictSync(ctx, environment, repository, transaction, invocationStash, options, completion)
}

func completeStrictSync(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, transaction *strictSyncTransaction, invocationStash *strictSyncStash, options strictSyncOptions, completion strictSyncCompletion) error {
	transaction.completing = true
	if invocationStash != nil {
		if restoreErr := restoreOwnedStrictSyncStash(ctx, environment, repository, transaction, *invocationStash, completion.BranchName, options.CommitMessages); restoreErr != nil {
			return restoreErr
		}
	}
	if finalizeErr := transaction.finalize(ctx); finalizeErr != nil {
		return finalizeErr
	}
	transaction.localFinalized = true
	if transaction.pushRejection != nil {
		return transaction.pushRejection
	}
	reportStrictSync(repository, environment, completion, options.ResolutionSource)
	return nil
}

func restoreOwnedStrictSyncStash(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, transaction *strictSyncTransaction, stash strictSyncStash, targetBranch string, commitMessages worktreeAdoptionCommitMessageOptions) error {
	service := mergeConflictResolutionService{
		executor:       environment.GitExecutor,
		repositoryPath: stash.Path,
		commitMessages: commitMessages,
		reporter: func(level shared.EventLevel, code string, message string, details map[string]string) {
			environment.ReportRepositoryEvent(repository, level, code, message, details)
		},
		editEvidence: transaction.editEvidence,
	}
	if restoreErr := restoreStrictSyncStash(ctx, environment.GitExecutor, stash, service, mergeConflictResolutionOptions{
		SourceReference: stash.CommitID,
		TargetBranch:    targetBranch,
	}); restoreErr != nil {
		return restoreErr
	}
	transaction.releaseStash(stash)
	return nil
}

type strictPullRequestBranchOptions struct {
	BranchName             string
	RemoteName             string
	BaseBranch             string
	DefaultBranch          string
	DirtyWorktree          bool
	KnownMergedPullRequest bool
	CommitMessages         worktreeAdoptionCommitMessageOptions
	PullRequest            strictSyncPullRequestMetadata
}

type strictPullRequestBranchResult struct {
	SyncedBranch string
	Publication  strictSyncReviewPublication
}

type strictSyncBranchTip struct {
	CommitID            string
	Exists              bool
	RemoteExists        bool
	HasLocalOnlyCommits bool
}

type strictSyncReviewPublication struct {
	status         strictSyncReviewPublicationStatus
	pullRequestURL string
}

type strictSyncReviewPublicationStatus uint8

const (
	strictSyncReviewUnpublished strictSyncReviewPublicationStatus = iota
	strictSyncBranchPublished
	strictSyncPullRequestCreated
	strictSyncPullRequestConfirmed
	strictSyncPullRequestCreatedSuffix = " (pull request created): "
	strictSyncPullRequestOpenSuffix    = " (pull request): "
	strictSyncRepositorySuffix         = " (repository): "
	strictSyncEmptyReviewMessage       = "pull request skipped for %q: no file changes against review base %q"
)

func (publication strictSyncReviewPublication) published() bool {
	return publication.status != strictSyncReviewUnpublished
}

func syncBaseBranch(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, remoteName string, baseBranch string, commitMessages worktreeAdoptionCommitMessageOptions) error {
	remoteReference := fmt.Sprintf("%s/%s", remoteName, baseBranch)
	remoteExists, remoteExistsErr := remoteReferenceExists(ctx, environment.GitExecutor, repository.Path, remoteReference)
	if remoteExistsErr != nil {
		return remoteExistsErr
	}
	if !remoteExists {
		return fmt.Errorf("remote base branch %q does not exist", remoteReference)
	}
	localExists, localExistsErr := localBranchExists(ctx, environment.GitExecutor, repository.Path, baseBranch)
	if localExistsErr != nil {
		return localExistsErr
	}
	if !localExists {
		return createStrictSyncTrackingBranch(ctx, environment.GitExecutor, repository.Path, remoteName, baseBranch)
	}
	if switchErr := switchToLocalOrRemoteBranchWithAdoption(ctx, environment, repository, remoteName, baseBranch, commitMessages); switchErr != nil {
		return switchErr
	}
	aheadCount, aheadErr := commitCount(ctx, environment.GitExecutor, repository.Path, fmt.Sprintf("%s..%s", remoteReference, baseBranch))
	if aheadErr != nil {
		return aheadErr
	}
	if aheadCount == 0 {
		return fastForwardRemoteBranchIntoLocal(ctx, environment.GitExecutor, repository.Path, remoteName, baseBranch)
	}
	if mergeErr := mergeRemoteBranchIntoLocal(ctx, environment, repository, environment.GitExecutor, repository.Path, remoteName, baseBranch, commitMessages); mergeErr != nil {
		return mergeErr
	}
	_, pushErr := publishStrictSyncBranch(ctx, environment, repository, remoteName, baseBranch, []string{gitPushSubcommandConstant, remoteName, baseBranch})
	return pushErr
}

func syncPullRequestBranch(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, options strictPullRequestBranchOptions) (strictPullRequestBranchResult, error) {
	remoteReference := fmt.Sprintf("%s/%s", options.RemoteName, options.BranchName)
	remoteExists, remoteExistsErr := remoteReferenceExists(ctx, environment.GitExecutor, repository.Path, remoteReference)
	if remoteExistsErr != nil {
		return strictPullRequestBranchResult{}, remoteExistsErr
	}

	repositoryIdentifier, identifierErr := strictSyncRepositoryIdentifier(ctx, environment, repository, options.RemoteName)
	if identifierErr != nil {
		return strictPullRequestBranchResult{}, identifierErr
	}
	if options.KnownMergedPullRequest {
		return syncKnownMergedPullRequestBranch(ctx, environment, repository, repositoryIdentifier, options)
	}

	if remoteExists {
		openPullRequest, pullRequestErr := openPullRequestForBranch(ctx, environment, repositoryIdentifier, options.BranchName)
		if pullRequestErr != nil {
			return strictPullRequestBranchResult{}, pullRequestErr
		}
		if openPullRequest == nil {
			mergedSyncResult, syncBaseBranchErr := syncBaseBranchAfterMergedPullRequest(ctx, environment, repository, repositoryIdentifier, options)
			if syncBaseBranchErr != nil {
				return strictPullRequestBranchResult{}, syncBaseBranchErr
			}
			if mergedSyncResult.SyncedBranch != "" {
				return mergedSyncResult, nil
			}
			publication, createPullRequestErr := syncExistingRemoteBranchWithoutPullRequest(ctx, environment, repository, repositoryIdentifier, options)
			if createPullRequestErr != nil {
				return strictPullRequestBranchResult{}, createPullRequestErr
			}
			return strictPullRequestBranchResult{Publication: publication}, nil
		}
		pullRequestBaseBranch, pullRequestBaseBranchErr := openPullRequestBaseBranch(*openPullRequest, options.BranchName)
		if pullRequestBaseBranchErr != nil {
			return strictPullRequestBranchResult{}, pullRequestBaseBranchErr
		}
		publication, linkErr := openPullRequestPublication(*openPullRequest)
		if linkErr != nil {
			return strictPullRequestBranchResult{}, linkErr
		}
		if switchErr := switchToLocalOrRemoteBranchWithAdoption(ctx, environment, repository, options.RemoteName, options.BranchName, options.CommitMessages); switchErr != nil {
			return strictPullRequestBranchResult{}, switchErr
		}
		aheadCount, aheadErr := commitCount(ctx, environment.GitExecutor, repository.Path, fmt.Sprintf("%s..%s", remoteReference, options.BranchName))
		if aheadErr != nil {
			return strictPullRequestBranchResult{}, aheadErr
		}
		if aheadCount > 0 {
			if mergeErr := mergeRemoteBranchIntoLocal(ctx, environment, repository, environment.GitExecutor, repository.Path, options.RemoteName, options.BranchName, options.CommitMessages); mergeErr != nil {
				return strictPullRequestBranchResult{}, mergeErr
			}
		} else if options.DirtyWorktree {
			if fastForwardErr := fastForwardRemoteBranchIntoLocal(ctx, environment.GitExecutor, repository.Path, options.RemoteName, options.BranchName); fastForwardErr != nil {
				return strictPullRequestBranchResult{}, fastForwardErr
			}
		} else if resetErr := executeGit(ctx, environment.GitExecutor, repository.Path, []string{gitResetSubcommandConstant, gitResetHardFlagConstant, remoteReference}); resetErr != nil {
			return strictPullRequestBranchResult{}, resetErr
		}
		if mergeErr := mergeBaseIntoBranch(ctx, environment, repository, environment.GitExecutor, repository.Path, options.RemoteName, pullRequestBaseBranch, options.BranchName, options.CommitMessages); mergeErr != nil {
			return strictPullRequestBranchResult{}, mergeErr
		}
		_, pushErr := publishStrictSyncBranch(ctx, environment, repository, options.RemoteName, options.BranchName, []string{gitPushSubcommandConstant, options.RemoteName, options.BranchName})
		return strictPullRequestBranchResult{Publication: publication}, pushErr
	}

	localExists, localExistsErr := localBranchExists(ctx, environment.GitExecutor, repository.Path, options.BranchName)
	if localExistsErr != nil {
		return strictPullRequestBranchResult{}, localExistsErr
	}
	if localExists {
		mergedSyncResult, syncBaseBranchErr := syncBaseBranchAfterMergedPullRequest(ctx, environment, repository, repositoryIdentifier, options)
		if syncBaseBranchErr != nil {
			return strictPullRequestBranchResult{}, syncBaseBranchErr
		}
		if mergedSyncResult.SyncedBranch != "" {
			return mergedSyncResult, nil
		}
		if switchErr := switchToLocalOrRemoteBranchWithAdoption(ctx, environment, repository, options.RemoteName, options.BranchName, options.CommitMessages); switchErr != nil {
			return strictPullRequestBranchResult{}, switchErr
		}
		if mergeErr := mergeBaseIntoBranch(ctx, environment, repository, environment.GitExecutor, repository.Path, options.RemoteName, options.BaseBranch, options.BranchName, options.CommitMessages); mergeErr != nil {
			return strictPullRequestBranchResult{}, mergeErr
		}
		publication, pullRequestErr := pushAndCreatePullRequest(ctx, environment, repository, repositoryIdentifier, options)
		if pullRequestErr != nil {
			return strictPullRequestBranchResult{}, pullRequestErr
		}
		return strictPullRequestBranchResult{Publication: publication}, nil
	}

	baseReference := fmt.Sprintf("%s/%s", options.RemoteName, options.BaseBranch)
	baseExists, baseExistsErr := remoteReferenceExists(ctx, environment.GitExecutor, repository.Path, baseReference)
	if baseExistsErr != nil {
		return strictPullRequestBranchResult{}, baseExistsErr
	}
	if !baseExists {
		return strictPullRequestBranchResult{}, fmt.Errorf("remote base branch %q does not exist", baseReference)
	}
	if createErr := createStrictSyncBranchFromCurrentCheckout(ctx, environment.GitExecutor, repository.Path, options.BranchName); createErr != nil {
		return strictPullRequestBranchResult{}, createErr
	}
	if mergeErr := mergeBaseIntoBranch(ctx, environment, repository, environment.GitExecutor, repository.Path, options.RemoteName, options.BaseBranch, options.BranchName, options.CommitMessages); mergeErr != nil {
		return strictPullRequestBranchResult{}, mergeErr
	}
	publication, pullRequestErr := pushAndCreatePullRequest(ctx, environment, repository, repositoryIdentifier, options)
	if pullRequestErr != nil {
		return strictPullRequestBranchResult{}, pullRequestErr
	}
	return strictPullRequestBranchResult{Publication: publication}, nil
}

func syncKnownMergedPullRequestBranch(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, repositoryIdentifier string, options strictPullRequestBranchOptions) (strictPullRequestBranchResult, error) {
	defaultBranch := strings.TrimSpace(options.DefaultBranch)
	if defaultBranch == "" {
		return strictPullRequestBranchResult{}, errors.New(strictSyncMissingDefaultBranchMessage)
	}
	if options.BaseBranch == options.BranchName {
		return strictPullRequestBranchResult{}, fmt.Errorf(strictSyncStackedReviewBaseCycleTemplate, options.BranchName)
	}
	target, syncErr := resolveMergedPullRequestBaseTarget(ctx, environment, repository, repositoryIdentifier, options.RemoteName, options.BaseBranch, defaultBranch, map[string]struct{}{
		options.BranchName: {},
	})
	if syncErr != nil {
		return strictPullRequestBranchResult{}, syncErr
	}
	syncBaseBranchConfirmed, confirmErr := confirmSyncBaseAfterMergedPullRequest(environment, options.BranchName, target.SyncedBranch)
	if confirmErr != nil {
		return strictPullRequestBranchResult{}, confirmErr
	}
	if !syncBaseBranchConfirmed {
		return strictPullRequestBranchResult{}, fmt.Errorf(strictSyncMissingPullRequestTemplate, options.BranchName)
	}
	return target, syncBaseBranch(ctx, environment, repository, options.RemoteName, target.SyncedBranch, options.CommitMessages)
}

func resolveMergedPullRequestBaseTarget(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, repositoryIdentifier string, remoteName string, branchName string, defaultBranch string, visitedBranches map[string]struct{}) (strictPullRequestBranchResult, error) {
	if _, visited := visitedBranches[branchName]; visited {
		return strictPullRequestBranchResult{}, fmt.Errorf(strictSyncStackedReviewBaseCycleTemplate, branchName)
	}
	visitedBranches[branchName] = struct{}{}
	if branchName == defaultBranch {
		return strictPullRequestBranchResult{SyncedBranch: branchName}, nil
	}

	openPullRequest, openPullRequestErr := openPullRequestForBranch(ctx, environment, repositoryIdentifier, branchName)
	if openPullRequestErr != nil {
		return strictPullRequestBranchResult{}, openPullRequestErr
	}
	if openPullRequest != nil {
		if _, baseBranchErr := openPullRequestBaseBranch(*openPullRequest, branchName); baseBranchErr != nil {
			return strictPullRequestBranchResult{}, baseBranchErr
		}
		publication, linkErr := openPullRequestPublication(*openPullRequest)
		return strictPullRequestBranchResult{SyncedBranch: branchName, Publication: publication}, linkErr
	}

	mergedPullRequest, mergedPullRequestErr := mergedPullRequestForCurrentBranchTip(ctx, environment, repository, repositoryIdentifier, remoteName, branchName)
	if mergedPullRequestErr != nil {
		return strictPullRequestBranchResult{}, mergedPullRequestErr
	}
	if mergedPullRequest != nil {
		mergedBaseBranch, mergedBaseBranchErr := openPullRequestBaseBranch(*mergedPullRequest, branchName)
		if mergedBaseBranchErr != nil {
			return strictPullRequestBranchResult{}, mergedBaseBranchErr
		}
		return resolveMergedPullRequestBaseTarget(ctx, environment, repository, repositoryIdentifier, remoteName, mergedBaseBranch, defaultBranch, visitedBranches)
	}

	baseReference := fmt.Sprintf("%s/%s", remoteName, branchName)
	remoteBaseExists, remoteBaseExistsErr := remoteReferenceExists(ctx, environment.GitExecutor, repository.Path, baseReference)
	if remoteBaseExistsErr != nil {
		return strictPullRequestBranchResult{}, remoteBaseExistsErr
	}
	if !remoteBaseExists {
		return strictPullRequestBranchResult{}, fmt.Errorf("remote base branch %q does not exist", baseReference)
	}
	return strictPullRequestBranchResult{SyncedBranch: branchName}, nil
}

func syncExistingRemoteBranchWithoutPullRequest(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, repositoryIdentifier string, options strictPullRequestBranchOptions) (strictSyncReviewPublication, error) {
	remoteReference := fmt.Sprintf("%s/%s", options.RemoteName, options.BranchName)

	if switchErr := switchToLocalOrRemoteBranchWithAdoption(ctx, environment, repository, options.RemoteName, options.BranchName, options.CommitMessages); switchErr != nil {
		return strictSyncReviewPublication{}, switchErr
	}
	aheadCount, aheadErr := commitCount(ctx, environment.GitExecutor, repository.Path, fmt.Sprintf("%s..%s", remoteReference, options.BranchName))
	if aheadErr != nil {
		return strictSyncReviewPublication{}, aheadErr
	}
	if aheadCount > 0 {
		if mergeErr := mergeRemoteBranchIntoLocal(ctx, environment, repository, environment.GitExecutor, repository.Path, options.RemoteName, options.BranchName, options.CommitMessages); mergeErr != nil {
			return strictSyncReviewPublication{}, mergeErr
		}
	} else if resetErr := executeGit(ctx, environment.GitExecutor, repository.Path, []string{gitResetSubcommandConstant, gitResetHardFlagConstant, remoteReference}); resetErr != nil {
		return strictSyncReviewPublication{}, resetErr
	}
	if mergeErr := mergeBaseIntoBranch(ctx, environment, repository, environment.GitExecutor, repository.Path, options.RemoteName, options.BaseBranch, options.BranchName, options.CommitMessages); mergeErr != nil {
		return strictSyncReviewPublication{}, mergeErr
	}
	return pushAndCreatePullRequest(ctx, environment, repository, repositoryIdentifier, options)
}

func branchHasCommitsBeyondBase(ctx context.Context, executor shared.GitExecutor, repositoryPath string, remoteName string, baseBranch string, branchName string) (bool, error) {
	return referenceHasCommitsBeyondBase(ctx, executor, repositoryPath, remoteName, baseBranch, branchName)
}

func referenceHasCommitsBeyondBase(ctx context.Context, executor shared.GitExecutor, repositoryPath string, remoteName string, baseBranch string, reference string) (bool, error) {
	baseReference := fmt.Sprintf("%s/%s", remoteName, baseBranch)
	aheadCount, aheadErr := commitCount(ctx, executor, repositoryPath, fmt.Sprintf("%s..%s", baseReference, reference))
	if aheadErr != nil {
		return false, aheadErr
	}
	return aheadCount > 0, nil
}

func syncBaseBranchAfterMergedPullRequest(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, repositoryIdentifier string, options strictPullRequestBranchOptions) (strictPullRequestBranchResult, error) {
	mergedPullRequest, mergedPullRequestErr := mergedPullRequestForCurrentBranchTip(ctx, environment, repository, repositoryIdentifier, options.RemoteName, options.BranchName)
	if mergedPullRequestErr != nil {
		return strictPullRequestBranchResult{}, mergedPullRequestErr
	}
	if mergedPullRequest == nil {
		return strictPullRequestBranchResult{}, nil
	}
	mergedBaseBranch, mergedBaseBranchErr := openPullRequestBaseBranch(*mergedPullRequest, options.BranchName)
	if mergedBaseBranchErr != nil {
		return strictPullRequestBranchResult{}, mergedBaseBranchErr
	}
	options.BaseBranch = mergedBaseBranch
	return syncKnownMergedPullRequestBranch(ctx, environment, repository, repositoryIdentifier, options)
}

func pushAndCreatePullRequest(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, repositoryIdentifier string, options strictPullRequestBranchOptions) (strictSyncReviewPublication, error) {
	ahead, aheadErr := branchHasCommitsBeyondBase(ctx, environment.GitExecutor, repository.Path, options.RemoteName, options.BaseBranch, options.BranchName)
	if aheadErr != nil {
		return strictSyncReviewPublication{}, aheadErr
	}
	if ahead {
		comparisonRange := fmt.Sprintf("%s/%s...%s", options.RemoteName, options.BaseBranch, options.BranchName)
		changes, changesErr := environment.GitExecutor.ExecuteGit(ctx, execshell.CommandDetails{
			Arguments:        []string{gitDiffSubcommandConstant, gitDiffNameOnlyFlagConstant, comparisonRange},
			WorkingDirectory: repository.Path,
		})
		if changesErr != nil {
			return strictSyncReviewPublication{}, fmt.Errorf("inspect file work for %q: %w", options.BranchName, changesErr)
		}
		ahead = strings.TrimSpace(changes.StandardOutput) != ""
	}
	if !ahead {
		published, pushErr := publishStrictSyncBranch(ctx, environment, repository, options.RemoteName, options.BranchName, []string{gitPushSubcommandConstant, gitPushSetUpstreamFlagConstant, options.RemoteName, options.BranchName})
		if pushErr != nil || !published {
			return strictSyncReviewPublication{}, pushErr
		}
		environment.ReportRepositoryEvent(repository, shared.EventLevelInfo, shared.EventCodeTaskSkip,
			fmt.Sprintf(strictSyncEmptyReviewMessage, options.BranchName, options.BaseBranch),
			map[string]string{"branch": options.BranchName, "base": options.BaseBranch, "reason": "empty_review_diff"})
		return strictSyncReviewPublication{status: strictSyncBranchPublished}, nil
	}
	pullRequestMetadata, pullRequestMetadataErr := resolveStrictSyncPullRequestMetadata(ctx, environment.GitExecutor, strictSyncPullRequestMetadataOptions{
		RepositoryPath: repository.Path,
		RemoteName:     options.RemoteName,
		BaseBranch:     options.BaseBranch,
		BranchName:     options.BranchName,
		PullRequest:    options.PullRequest,
		CommitMessages: options.CommitMessages,
	})
	if pullRequestMetadataErr != nil {
		return strictSyncReviewPublication{}, pullRequestMetadataErr
	}
	published, pushErr := publishStrictSyncBranch(ctx, environment, repository, options.RemoteName, options.BranchName, []string{gitPushSubcommandConstant, gitPushSetUpstreamFlagConstant, options.RemoteName, options.BranchName})
	if pushErr != nil || !published {
		return strictSyncReviewPublication{}, pushErr
	}
	return createPullRequest(ctx, environment, repository, githubcli.PullRequestCreateOptions{
		Repository: repositoryIdentifier,
		Base:       options.BaseBranch,
		Head:       options.BranchName,
		Title:      pullRequestMetadata.Title,
		Body:       pullRequestMetadata.Body,
	})
}

func switchToLocalOrRemoteBranch(ctx context.Context, executor shared.GitExecutor, repositoryPath string, remoteName string, branchName string) error {
	if switchErr := executeGit(ctx, executor, repositoryPath, []string{gitSwitchSubcommandConstant, gitSwitchNoGuessFlagConstant, branchName}); switchErr == nil {
		return nil
	} else if !isBranchMissingError(switchErr) {
		return switchErr
	}
	return createStrictSyncTrackingBranch(ctx, executor, repositoryPath, remoteName, branchName)
}

func createStrictSyncTrackingBranch(ctx context.Context, executor shared.GitExecutor, repositoryPath string, remoteName string, branchName string) error {
	configCount := 0
	if configuredCount := os.Getenv(gitConfigCountEnvironmentConstant); configuredCount != "" {
		var parseErr error
		configCount, parseErr = strconv.Atoi(configuredCount)
		if parseErr != nil {
			return fmt.Errorf("read Git configuration count: %w", parseErr)
		}
		if configCount < 0 {
			return errors.New("git configuration count must not be negative")
		}
	}
	// An explicit fetch can supply a ref outside the configured fetch set.
	// Bind its tracking identity for this command without changing that set.
	return executeGitDetails(ctx, executor, execshell.CommandDetails{
		Arguments:        []string{gitSwitchSubcommandConstant, gitCreateBranchFlagConstant, branchName, gitSwitchTrackFlagConstant, fmt.Sprintf("%s/%s", remoteName, branchName)},
		WorkingDirectory: repositoryPath,
		EnvironmentVariables: map[string]string{
			gitConfigCountEnvironmentConstant:                                   strconv.Itoa(configCount + 1),
			fmt.Sprintf(gitConfigKeyEnvironmentTemplateConstant, configCount):   fmt.Sprintf(gitRemoteFetchConfigTemplateConstant, remoteName),
			fmt.Sprintf(gitConfigValueEnvironmentTemplateConstant, configCount): fmt.Sprintf(gitFetchRemoteBranchRefspecTemplateConstant, branchName, remoteName, branchName),
		},
	})
}

func switchToLocalOrRemoteBranchWithAdoption(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, remoteName string, branchName string, commitMessages worktreeAdoptionCommitMessageOptions) error {
	return newWorktreeAdoptionService(environment, repository).Change(ctx, worktreeAdoptionChangeOptions{
		BranchName:                 branchName,
		RemoteName:                 remoteName,
		CommitMessages:             commitMessages,
		RefetchRemoteAfterAdoption: true,
		Change: func() error {
			return switchToLocalOrRemoteBranch(ctx, environment.GitExecutor, repository.Path, remoteName, branchName)
		},
	})
}

func mergeBaseIntoBranch(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, executor shared.GitExecutor, repositoryPath string, remoteName string, baseBranch string, branchName string, commitMessages worktreeAdoptionCommitMessageOptions) error {
	baseReference := fmt.Sprintf("%s/%s", remoteName, baseBranch)
	return mergeReferenceIntoBranch(ctx, environment, repository, executor, repositoryPath, baseReference, branchName, commitMessages)
}

func mergeRemoteBranchIntoLocal(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, executor shared.GitExecutor, repositoryPath string, remoteName string, branchName string, commitMessages worktreeAdoptionCommitMessageOptions) error {
	return mergeBaseIntoBranch(ctx, environment, repository, executor, repositoryPath, remoteName, branchName, branchName, commitMessages)
}

func mergeReferenceIntoBranch(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, executor shared.GitExecutor, repositoryPath string, sourceReference string, branchName string, commitMessages worktreeAdoptionCommitMessageOptions) error {
	if mergeErr := executeGit(ctx, executor, repositoryPath, []string{gitMergeSubcommandConstant, gitMergeNoEditFlagConstant, sourceReference}); mergeErr != nil {
		return resolveMergeConflictOrError(ctx, environment, repository, executor, repositoryPath, sourceReference, branchName, fmt.Sprintf(strictSyncConflictTemplate, sourceReference, branchName), commitMessages, mergeErr)
	}
	return nil
}

func fastForwardRemoteBranchIntoLocal(ctx context.Context, executor shared.GitExecutor, repositoryPath string, remoteName string, branchName string) error {
	remoteReference := fmt.Sprintf("%s/%s", remoteName, branchName)
	if mergeErr := executeGit(ctx, executor, repositoryPath, []string{gitMergeSubcommandConstant, gitMergeFastForwardOnlyFlagConstant, remoteReference}); mergeErr != nil {
		return fmt.Errorf("%s: %w", fmt.Sprintf(strictSyncFastForwardTemplate, remoteName, branchName, branchName), mergeErr)
	}
	return nil
}

func openPullRequestForBranch(ctx context.Context, environment *workflow.Environment, repositoryIdentifier string, branchName string) (*githubcli.PullRequest, error) {
	return pullRequestForBranchWithState(ctx, environment, repositoryIdentifier, "", branchName, githubcli.PullRequestStateOpen)
}

func pullRequestForBranchWithState(ctx context.Context, environment *workflow.Environment, repositoryIdentifier string, baseBranch string, branchName string, state githubcli.PullRequestState) (*githubcli.PullRequest, error) {
	pullRequests, pullRequestErr := pullRequestsForBranchWithState(ctx, environment, repositoryIdentifier, baseBranch, branchName, state)
	if pullRequestErr != nil {
		return nil, pullRequestErr
	}
	for _, pullRequest := range pullRequests {
		if strings.TrimSpace(pullRequest.HeadRefName) == branchName && !pullRequest.IsCrossRepository() {
			matchedPullRequest := pullRequest
			return &matchedPullRequest, nil
		}
	}
	return nil, nil
}

func pullRequestsForBranchWithState(ctx context.Context, environment *workflow.Environment, repositoryIdentifier string, baseBranch string, branchName string, state githubcli.PullRequestState) ([]githubcli.PullRequest, error) {
	if environment.GitHubClient == nil {
		return nil, errors.New(strictSyncMissingGitHubClientMessage)
	}
	pullRequests, pullRequestErr := environment.GitHubClient.ListPullRequests(ctx, repositoryIdentifier, githubcli.PullRequestListOptions{
		State:       state,
		BaseBranch:  baseBranch,
		HeadBranch:  branchName,
		ResultLimit: 100,
	})
	if pullRequestErr != nil {
		return nil, pullRequestErr
	}
	return pullRequests, nil
}

func mergedPullRequestForCurrentBranchTip(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, repositoryIdentifier string, remoteName string, branchName string) (*githubcli.PullRequest, error) {
	pullRequests, pullRequestErr := pullRequestsForBranchWithState(ctx, environment, repositoryIdentifier, "", branchName, githubcli.PullRequestStateMerged)
	if pullRequestErr != nil {
		return nil, pullRequestErr
	}
	branchTip, branchTipErr := currentStrictSyncBranchTip(ctx, environment.GitExecutor, repository.Path, remoteName, branchName)
	if branchTipErr != nil {
		return nil, branchTipErr
	}
	hasUnpublishedLocalWork := branchTip.HasLocalOnlyCommits
	if hasUnpublishedLocalWork && len(pullRequests) > 0 {
		published, publishedErr := strictSyncLocalWorkPublished(ctx, environment.GitExecutor, repository.Path, branchName, branchTip.CommitID)
		if publishedErr != nil {
			return nil, publishedErr
		}
		hasUnpublishedLocalWork = !published
	}
	matchingPullRequests := make([]githubcli.PullRequest, 0, len(pullRequests))
	for _, pullRequest := range pullRequests {
		if strings.TrimSpace(pullRequest.HeadRefName) != branchName {
			continue
		}
		headRefOID := strings.TrimSpace(pullRequest.HeadRefOID)
		if headRefOID == "" {
			return nil, fmt.Errorf(strictSyncMissingPullRequestHeadOIDTemplate, branchName)
		}
		matchingPullRequests = append(matchingPullRequests, pullRequest)
		if !branchTip.Exists || (!hasUnpublishedLocalWork && headRefOID == branchTip.CommitID) {
			matchedPullRequest := pullRequest
			return &matchedPullRequest, nil
		}
	}
	if hasUnpublishedLocalWork {
		return nil, nil
	}
	for _, pullRequest := range matchingPullRequests {
		headCommit, headCommitErr := ensureStrictSyncPullRequestHeadCommit(ctx, environment.GitExecutor, repository.Path, remoteName, pullRequest)
		if headCommitErr != nil {
			return nil, headCommitErr
		}
		ancestorCommit, descendantCommit := branchTip.CommitID, headCommit
		if branchTip.RemoteExists {
			ancestorCommit, descendantCommit = headCommit, branchTip.CommitID
		}
		isAncestor, ancestryErr := strictSyncCommitIsAncestor(ctx, environment.GitExecutor, repository.Path, ancestorCommit, descendantCommit)
		if ancestryErr != nil {
			return nil, ancestryErr
		}
		if !isAncestor {
			continue
		}
		if branchTip.RemoteExists {
			changes, changesErr := environment.GitExecutor.ExecuteGit(ctx, execshell.CommandDetails{
				Arguments:        []string{gitDiffSubcommandConstant, gitDiffNameOnlyFlagConstant, headCommit, branchTip.CommitID},
				WorkingDirectory: repository.Path,
			})
			if changesErr != nil {
				return nil, fmt.Errorf("compare branch %q with merged pull request %d: %w", branchName, pullRequest.Number, changesErr)
			}
			if strings.TrimSpace(changes.StandardOutput) != "" {
				continue
			}
		}
		matchedPullRequest := pullRequest
		return &matchedPullRequest, nil
	}
	return nil, nil
}

func strictSyncLocalWorkPublished(ctx context.Context, executor shared.GitExecutor, repositoryPath string, branchName string, remoteCommit string) (bool, error) {
	// A different local history can contain only changes already published remotely.
	// Compare the merge result: the local tree can lack newer remote files.
	mergedTree, mergeErr := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments: []string{gitMergeTreeSubcommandConstant, gitMergeTreeWriteTreeFlagConstant, gitMergeTreeNoMessagesFlagConstant,
			remoteCommit, fmt.Sprintf("refs/heads/%s", branchName)},
		WorkingDirectory: repositoryPath,
	})
	if mergeErr != nil {
		var commandFailure execshell.CommandFailedError
		if errors.As(mergeErr, &commandFailure) && commandFailure.Result.ExitCode == 1 {
			return false, nil
		}
		return false, fmt.Errorf("compare local branch %q with remote commit %q: %w", branchName, remoteCommit, mergeErr)
	}
	mergedTreeID := strings.TrimSpace(mergedTree.StandardOutput)
	if mergedTreeID == "" {
		return false, fmt.Errorf("compare local branch %q with remote commit %q: empty merge tree", branchName, remoteCommit)
	}
	remoteTree, remoteTreeExists, remoteTreeErr := strictSyncReferenceCommit(ctx, executor, repositoryPath, remoteCommit+gitTreePeelSuffixConstant)
	if remoteTreeErr != nil {
		return false, fmt.Errorf("read remote tree for branch %q: %w", branchName, remoteTreeErr)
	}
	if !remoteTreeExists {
		return false, fmt.Errorf("read remote tree for branch %q: commit %q has no tree", branchName, remoteCommit)
	}
	return mergedTreeID == remoteTree, nil
}

func ensureStrictSyncPullRequestHeadCommit(ctx context.Context, executor shared.GitExecutor, repositoryPath string, remoteName string, pullRequest githubcli.PullRequest) (string, error) {
	headRefOID := strings.TrimSpace(pullRequest.HeadRefOID)
	headCommit, headExists, headCommitErr := strictSyncReferenceCommit(ctx, executor, repositoryPath, headRefOID+gitCommitPeelSuffixConstant)
	if headCommitErr != nil {
		return "", fmt.Errorf("resolve merged pull request %d head commit %q: %w", pullRequest.Number, headRefOID, headCommitErr)
	}
	if headExists {
		if headCommit != headRefOID {
			return "", fmt.Errorf("merged pull request %d head resolved to %q instead of %q", pullRequest.Number, headCommit, headRefOID)
		}
		return headCommit, nil
	}
	pullRequestHeadReference := fmt.Sprintf(gitPullRequestHeadReferenceTemplateConstant, pullRequest.Number)
	if fetchErr := executeGit(ctx, executor, repositoryPath, []string{
		gitFetchSubcommandConstant,
		gitFetchNoTagsFlagConstant,
		remoteName,
		pullRequestHeadReference,
	}); fetchErr != nil {
		return "", fmt.Errorf("fetch merged pull request %d head %q from %q: %w", pullRequest.Number, pullRequestHeadReference, remoteName, fetchErr)
	}
	fetchedHead, fetchedHeadExists, fetchedHeadErr := strictSyncReferenceCommit(ctx, executor, repositoryPath, gitFetchHeadReferenceConstant+gitCommitPeelSuffixConstant)
	if fetchedHeadErr != nil {
		return "", fmt.Errorf("resolve fetched pull request %d head: %w", pullRequest.Number, fetchedHeadErr)
	}
	if !fetchedHeadExists {
		return "", fmt.Errorf("fetched pull request %d head did not resolve to a commit", pullRequest.Number)
	}
	if fetchedHead != headRefOID {
		return "", fmt.Errorf("fetched pull request %d head resolved to %q instead of %q", pullRequest.Number, fetchedHead, headRefOID)
	}
	return fetchedHead, nil
}

func strictSyncCommitIsAncestor(ctx context.Context, executor shared.GitExecutor, repositoryPath string, ancestorCommit string, descendantCommit string) (bool, error) {
	_, ancestryErr := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments: []string{
			gitMergeBaseSubcommandConstant,
			gitMergeBaseIsAncestorFlagConstant,
			ancestorCommit,
			descendantCommit,
		},
		WorkingDirectory: repositoryPath,
	})
	if ancestryErr == nil {
		return true, nil
	}
	var commandFailure execshell.CommandFailedError
	if errors.As(ancestryErr, &commandFailure) && commandFailure.Result.ExitCode == 1 {
		return false, nil
	}
	return false, fmt.Errorf("verify commit %q is an ancestor of commit %q: %w", ancestorCommit, descendantCommit, ancestryErr)
}

func currentStrictSyncBranchTip(ctx context.Context, executor shared.GitExecutor, repositoryPath string, remoteName string, branchName string) (strictSyncBranchTip, error) {
	remoteReference := fmt.Sprintf("%s/%s", remoteName, branchName)
	remoteCommit, remoteExists, remoteCommitErr := strictSyncReferenceCommit(ctx, executor, repositoryPath, remoteReference)
	if remoteCommitErr != nil {
		return strictSyncBranchTip{}, remoteCommitErr
	}
	localReference := fmt.Sprintf("refs/heads/%s", branchName)
	localCommit, localExists, localCommitErr := strictSyncReferenceCommit(ctx, executor, repositoryPath, localReference)
	if localCommitErr != nil {
		return strictSyncBranchTip{}, localCommitErr
	}
	if !remoteExists {
		return strictSyncBranchTip{CommitID: localCommit, Exists: localExists}, nil
	}
	if !localExists {
		return strictSyncBranchTip{CommitID: remoteCommit, Exists: true, RemoteExists: true}, nil
	}
	localAheadCount, localAheadErr := commitCount(ctx, executor, repositoryPath, fmt.Sprintf("%s..%s", remoteReference, localReference))
	if localAheadErr != nil {
		return strictSyncBranchTip{}, localAheadErr
	}
	return strictSyncBranchTip{
		CommitID:            remoteCommit,
		Exists:              true,
		RemoteExists:        true,
		HasLocalOnlyCommits: localAheadCount > 0,
	}, nil
}

func strictSyncReferenceCommit(ctx context.Context, executor shared.GitExecutor, repositoryPath string, reference string) (string, bool, error) {
	result, referenceErr := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{gitRevParseSubcommandConstant, gitVerifyFlagConstant, reference},
		WorkingDirectory: repositoryPath,
	})
	if referenceErr != nil {
		if isBranchMissingError(referenceErr) {
			return "", false, nil
		}
		return "", false, referenceErr
	}
	commitID := strings.TrimSpace(result.StandardOutput)
	if commitID == "" {
		return "", false, fmt.Errorf(strictSyncEmptyReferenceCommitTemplate, reference)
	}
	return commitID, true, nil
}

func openPullRequestBaseBranch(pullRequest githubcli.PullRequest, branchName string) (string, error) {
	baseBranch := strings.TrimSpace(pullRequest.BaseRefName)
	if baseBranch != "" {
		return baseBranch, nil
	}
	return "", fmt.Errorf(strictSyncMissingPullRequestBaseTemplate, branchName)
}

func confirmSyncBaseAfterMergedPullRequest(environment *workflow.Environment, branchName string, baseBranch string) (bool, error) {
	if environment == nil {
		return false, nil
	}
	if environment.PromptState != nil && environment.PromptState.IsAssumeYesEnabled() {
		return true, nil
	}
	if environment.Prompter == nil {
		return false, nil
	}
	confirmation, confirmErr := environment.Prompter.Confirm(fmt.Sprintf(strictSyncMergedPullRequestPromptTemplate, branchName, baseBranch, baseBranch))
	if confirmErr != nil {
		return false, confirmErr
	}
	return confirmation.Confirmed, nil
}

func strictSyncRepositoryIdentifier(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, remoteName string) (string, error) {
	result, remoteErr := environment.GitExecutor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{gitRemoteSubcommandConstant, gitRemoteGetURLSubcommandConstant, remoteName},
		WorkingDirectory: repository.Path,
	})
	if remoteErr != nil {
		return "", fmt.Errorf("resolve repository for remote %q: %w", remoteName, remoteErr)
	}
	return strictSyncGitHubIdentifier(remoteName, result.StandardOutput)
}

func strictSyncGitHubIdentifier(remoteName, remoteURL string) (string, error) {
	remote, parseErr := gitrepo.ParseRemoteURL(remoteURL)
	if parseErr != nil || !strings.EqualFold(remote.Host, "github.com") {
		return "", fmt.Errorf("resolve repository for remote %q: %w", remoteName, errors.New(strictSyncMissingRepositoryMessage))
	}
	return remote.Owner + "/" + remote.Repository, nil
}

func localBranchExists(ctx context.Context, executor shared.GitExecutor, repositoryPath string, branchName string) (bool, error) {
	localReference := fmt.Sprintf("refs/heads/%s", strings.TrimSpace(branchName))
	_, err := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{gitRevParseSubcommandConstant, gitVerifyFlagConstant, localReference},
		WorkingDirectory: repositoryPath,
	})
	if err == nil {
		return true, nil
	}
	if isBranchMissingError(err) {
		return false, nil
	}
	return false, err
}

func remoteReferenceExists(ctx context.Context, executor shared.GitExecutor, repositoryPath string, reference string) (bool, error) {
	_, err := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{gitRevParseSubcommandConstant, gitVerifyFlagConstant, reference},
		WorkingDirectory: repositoryPath,
	})
	if err == nil {
		return true, nil
	}
	if isBranchMissingError(err) {
		return false, nil
	}
	return false, err
}

func commitCount(ctx context.Context, executor shared.GitExecutor, repositoryPath string, revisionRange string) (int, error) {
	result, err := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{gitRevListSubcommandConstant, gitRevListCountFlagConstant, revisionRange},
		WorkingDirectory: repositoryPath,
	})
	if err != nil {
		return 0, err
	}
	trimmed := strings.TrimSpace(result.StandardOutput)
	if trimmed == "" {
		return 0, nil
	}
	var count int
	if _, scanErr := fmt.Sscanf(trimmed, "%d", &count); scanErr != nil {
		return 0, scanErr
	}
	return count, nil
}

func reportStrictSync(repository *workflow.RepositoryState, environment *workflow.Environment, completion strictSyncCompletion, source string) {
	created := completion.Publication.status == strictSyncPullRequestCreated
	details := map[string]string{
		"branch":  completion.BranchName,
		"source":  strings.TrimSpace(source),
		"created": fmt.Sprintf("%t", created),
	}
	if completion.Stashed {
		details["stash"] = "true"
	}
	message := fmt.Sprintf("→ %s", completion.BranchName)
	if pullRequestURL := completion.Publication.pullRequestURL; pullRequestURL != "" {
		suffix := strictSyncPullRequestOpenSuffix
		if created {
			suffix = strictSyncPullRequestCreatedSuffix
		}
		message += suffix + pullRequestURL
		details["pull_request_url"] = pullRequestURL
	} else {
		message += strictSyncRepositorySuffix + completion.RepositoryURL
		details["repository_url"] = completion.RepositoryURL
	}
	environment.ReportRepositoryEvent(repository, shared.EventLevelInfo, shared.EventCodeRepoSwitched, message, details)
	if environment.Output != nil {
		fmt.Fprintf(environment.Output, branchStrictSyncMessageTemplate, repository.Path, completion.BranchName)
	}
}

func pullModeForRefreshState() pullMode {
	return pullModeFastForwardOnly
}

func branchHasTrackingRemote(ctx context.Context, executor shared.GitExecutor, repositoryPath string, branchName string) (bool, error) {
	if executor == nil {
		return false, errors.New("git executor required to inspect tracking state")
	}
	configKey := fmt.Sprintf("branch.%s.remote", branchName)
	_, err := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{"config", "--get", configKey},
		WorkingDirectory: repositoryPath,
	})
	if err == nil {
		return true, nil
	}
	var commandFailure execshell.CommandFailedError
	if errors.As(err, &commandFailure) && commandFailure.Result.ExitCode == 1 {
		return false, nil
	}
	return false, err
}

func ensureTrackingRemote(ctx context.Context, executor shared.GitExecutor, repositoryPath string, remoteName string, branchName string) (bool, error) {
	trimmedRemote := strings.TrimSpace(remoteName)
	trimmedBranch := strings.TrimSpace(branchName)
	if len(trimmedRemote) == 0 || len(trimmedBranch) == 0 {
		return false, nil
	}
	if executor == nil {
		return false, errors.New("git executor required to configure tracking remote")
	}
	environment := map[string]string{gitTerminalPromptEnvironmentNameConstant: gitTerminalPromptEnvironmentDisableValue}
	remoteReference := fmt.Sprintf("%s/%s", trimmedRemote, trimmedBranch)
	_, err := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:            []string{gitRevParseSubcommandConstant, gitVerifyFlagConstant, remoteReference},
		WorkingDirectory:     repositoryPath,
		EnvironmentVariables: environment,
	})
	if err != nil {
		if isBranchMissingError(err) {
			return false, nil
		}
		return false, fmt.Errorf("failed to verify remote branch %q: %w", remoteReference, err)
	}
	setUpstreamFlag := fmt.Sprintf("%s=%s", gitSetUpstreamToFlagConstant, remoteReference)
	_, err = executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:            []string{gitBranchSubcommandConstant, setUpstreamFlag, trimmedBranch},
		WorkingDirectory:     repositoryPath,
		EnvironmentVariables: environment,
	})
	if err != nil {
		return false, fmt.Errorf("failed to configure tracking remote for %s: %w", trimmedBranch, err)
	}
	return true, nil
}

func stringOption(options map[string]any, key string) (string, error) {
	raw, exists := options[key]
	if !exists {
		return "", nil
	}
	switch typed := raw.(type) {
	case string:
		return strings.TrimSpace(typed), nil
	default:
		return "", fmt.Errorf("%s must be a string", key)
	}
}

func performBranchRestore(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, spec *workflow.BranchRestoreSpec) error {
	if environment == nil || repository == nil || spec == nil {
		return nil
	}
	if environment.Variables == nil {
		return fmt.Errorf("capture %s is not defined", spec.Name)
	}

	value, exists := environment.Variables.Get(spec.Name)
	if !exists || len(strings.TrimSpace(value)) == 0 {
		return fmt.Errorf("capture %s is not defined", spec.Name)
	}

	restoreKind := spec.Kind
	if !spec.KindExplicit {
		if recordedKind, ok := environment.CaptureKindForVariable(spec.Name); ok {
			restoreKind = recordedKind
		}
	}
	if restoreKind == "" {
		restoreKind = workflow.CaptureKindBranch
	}

	switch restoreKind {
	case workflow.CaptureKindBranch:
		service, serviceError := NewService(ServiceDependencies{
			GitExecutor: environment.GitExecutor,
			Logger:      environment.Logger,
		})
		if serviceError != nil {
			return serviceError
		}
		_, changeErr := service.Change(ctx, Options{
			RepositoryPath: repository.Path,
			BranchName:     strings.TrimSpace(value),
		})
		return changeErr
	case workflow.CaptureKindCommit:
		if environment.GitExecutor == nil {
			return errors.New("git executor required to restore commit")
		}
		command := execshell.CommandDetails{
			Arguments:        []string{"checkout", strings.TrimSpace(value)},
			WorkingDirectory: repository.Path,
		}
		_, execErr := environment.GitExecutor.ExecuteGit(ctx, command)
		return execErr
	default:
		return fmt.Errorf("unsupported restore value %q", restoreKind)
	}
}

func captureBranchState(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, spec *workflow.BranchCaptureSpec) error {
	if environment == nil || repository == nil || spec == nil {
		return nil
	}
	if environment.RepositoryManager == nil {
		return errors.New("repository manager required to capture branch state")
	}
	if environment.Variables == nil {
		environment.Variables = workflow.NewVariableStore()
	}

	var capturedValue string
	switch spec.Kind {
	case workflow.CaptureKindBranch:
		currentBranch, branchErr := environment.RepositoryManager.GetCurrentBranch(ctx, repository.Path)
		if branchErr != nil {
			return branchErr
		}
		if len(strings.TrimSpace(currentBranch)) == 0 {
			return errors.New("cannot capture current branch: repository is not on a named branch")
		}
		capturedValue = strings.TrimSpace(currentBranch)
	case workflow.CaptureKindCommit:
		if environment.GitExecutor == nil {
			return errors.New("git executor required to capture commit")
		}
		command := execshell.CommandDetails{
			Arguments:        []string{"rev-parse", "HEAD"},
			WorkingDirectory: repository.Path,
		}
		result, execErr := environment.GitExecutor.ExecuteGit(ctx, command)
		if execErr != nil {
			return execErr
		}
		capturedValue = strings.TrimSpace(result.StandardOutput)
	default:
		return fmt.Errorf("unsupported capture value %q", spec.Kind)
	}

	environment.StoreCaptureValue(spec.Name, capturedValue, spec.Overwrite)
	environment.RecordCaptureKind(spec.Name, spec.Kind)
	return nil
}

func stashTrackedChanges(ctx context.Context, executor shared.GitExecutor, repositoryPath string) error {
	if executor == nil {
		return errors.New(stashExecutorMissingMessageConstant)
	}
	if _, err := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{gitStashSubcommandConstant, gitStashPushSubcommandConstant},
		WorkingDirectory: repositoryPath,
	}); err != nil {
		return fmt.Errorf(stashTrackedChangesFailureTemplateConstant, err)
	}
	return nil
}

func restoreStashedChanges(ctx context.Context, executor shared.GitExecutor, repositoryPath string, stashPushCount int) error {
	if executor == nil {
		return errors.New(stashExecutorMissingMessageConstant)
	}
	for i := 0; i < stashPushCount; i++ {
		if _, err := executor.ExecuteGit(ctx, execshell.CommandDetails{
			Arguments:        []string{gitStashSubcommandConstant, gitStashPopSubcommandConstant},
			WorkingDirectory: repositoryPath,
		}); err != nil {
			return fmt.Errorf(restoreStashedChangesFailureTemplateConstant, err)
		}
	}
	return nil
}

func optionalStringOption(options map[string]any, key string) (string, error) {
	value, err := stringOption(options, key)
	if err != nil {
		return "", err
	}
	return value, nil
}

func boolOption(options map[string]any, key string) (bool, error) {
	return boolOptionDefault(options, key, false)
}

func boolOptionDefault(options map[string]any, key string, defaultValue bool) (bool, error) {
	raw, exists := options[key]
	if !exists {
		return defaultValue, nil
	}
	switch typed := raw.(type) {
	case bool:
		return typed, nil
	case string:
		trimmed := strings.TrimSpace(strings.ToLower(typed))
		if trimmed == "" {
			return defaultValue, nil
		}
		if trimmed == "true" {
			return true, nil
		}
		if trimmed == "false" {
			return false, nil
		}
	default:
		return false, fmt.Errorf("%s must be boolean", key)
	}
	return false, fmt.Errorf("%s must be boolean", key)
}

func summarizeStatusEntries(entries []string) string {
	if len(entries) == 0 {
		return ""
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		path := worktree.StatusEntryPath(entry)
		if len(path) == 0 {
			path = entry
		}
		if len(path) == 0 {
			continue
		}
		paths = append(paths, path)
	}
	if len(paths) == 0 {
		return ""
	}
	return strings.Join(paths, ", ")
}
