package syncflow

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tyemirov/gix/internal/commitmsg"
	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/llmclient"
	"github.com/tyemirov/gix/internal/repos/shared"
	"github.com/tyemirov/gix/internal/workflow"
	"github.com/tyemirov/utils/llm"
)

const (
	gitWorktreeSubcommandConstant            = "worktree"
	gitWorktreeListSubcommandConstant        = "list"
	gitWorktreeRemoveSubcommandConstant      = "remove"
	gitWorktreePruneSubcommandConstant       = "prune"
	gitWorktreeRepairSubcommandConstant      = "repair"
	gitPorcelainFlagConstant                 = "--porcelain"
	gitPorcelainBranchFlagConstant           = "--branch"
	gitSwitchDetachFlagConstant              = "--detach"
	gitStatusSubcommand                      = "status"
	gitAddSubcommand                         = "add"
	gitCommitSubcommand                      = "commit"
	gitPushSubcommand                        = "push"
	gitRevListSubcommand                     = "rev-list"
	gitAddAllFlag                            = "--all"
	gitCommitMessageFlag                     = "-m"
	gitPushSetUpstreamFlag                   = "--set-upstream"
	gitRevListCountFlag                      = "--count"
	gitBranchReferencePrefix                 = "refs/heads/"
	gitStatusBranchHeaderPrefix              = "## "
	gitStatusAheadMarker                     = "ahead "
	gitBranchAlreadyUsedByWorktreeIndicator  = "already used by worktree"
	worktreeListFailureTemplate              = "failed to list worktrees before switching to %q: %w"
	worktreeStatusFailureTemplate            = "failed to inspect worktree %s: %w"
	worktreeLockedFailureTemplate            = "target branch %q is checked out in locked worktree %s"
	worktreeStageFailureTemplate             = "failed to stage sibling worktree changes at %s: %w"
	worktreeCommitFailureTemplate            = "failed to commit sibling worktree changes at %s: %w"
	worktreePushFailureTemplate              = "failed to push adopted worktree branch %q from %s: %w"
	worktreePushInspectionFailureTemplate    = "failed to inspect push requirement for branch %q against %q from %s: %w"
	worktreeRemoteInspectionFailureTemplate  = "failed to inspect remote branch %q from %s: %w"
	worktreeKindInspectionFailureTemplate    = "failed to inspect worktree kind at %s: %w"
	worktreeRemoveFailureTemplate            = "failed to remove sibling worktree %s: %w"
	worktreeDetachFailureTemplate            = "failed to detach sibling main worktree %s: %w"
	worktreePruneFailureTemplate             = "failed to prune worktrees after removing %s: %w"
	worktreeStalePruneFailureTemplate        = "failed to prune stale worktree metadata for branch %q at %s: %w"
	worktreeMessageClientFailureTemplate     = "failed to initialize commit message client: %w"
	worktreeMessageGenerationFailureTemplate = "failed to generate commit message for sibling worktree %s: %w"
	worktreeAdoptionChangeMissing            = "worktree adoption change function not configured"
	worktreeAdoptDetectedMessage             = "adopting sibling worktree"
	worktreeAdoptCommitMessage               = "committed sibling worktree changes"
	worktreeAdoptPushMessage                 = "pushed sibling worktree branch"
	worktreeAdoptRemoveMessage               = "removed sibling worktree"
	worktreeAdoptDetachMessage               = "detached sibling main worktree"
	worktreeAdoptPruneMessage                = "pruned worktree metadata"
	worktreeAdoptPruneStaleMessage           = "pruned stale worktree metadata"
)

const (
	worktreeDirectoryOwnerWriteExecute         = 0o300
	worktreeRemovalPreparationFailureTemplate  = "failed to prepare sibling worktree %s for removal: %w"
	worktreeDirectoryInspectionFailureTemplate = "failed to inspect sibling worktree directory %s before removal: %w"
	worktreeDirectoryPermissionFailureTemplate = "failed to restore owner write and execute permission on sibling worktree directory %s: %w"
)

type worktreeAdoptionOptions struct {
	BranchName          string
	RemoteName          string
	CommitMessages      worktreeAdoptionCommitMessageOptions
	PublishBeforeChange bool
}

type worktreeAdoptionChangeOptions struct {
	BranchName                 string
	RemoteName                 string
	CommitMessages             worktreeAdoptionCommitMessageOptions
	PublishBeforeChange        bool
	RefetchRemoteAfterAdoption bool
	Change                     func() error
}

type worktreeAdoptionService struct {
	environment *workflow.Environment
	repository  *workflow.RepositoryState
}

func newWorktreeAdoptionService(environment *workflow.Environment, repository *workflow.RepositoryState) worktreeAdoptionService {
	return worktreeAdoptionService{
		environment: environment,
		repository:  repository,
	}
}

func (service worktreeAdoptionService) Change(ctx context.Context, options worktreeAdoptionChangeOptions) error {
	if options.Change == nil {
		return errors.New(worktreeAdoptionChangeMissing)
	}

	changeErr := options.Change()
	if changeErr == nil {
		return nil
	}
	if !isBranchAlreadyUsedByWorktreeError(changeErr) {
		return changeErr
	}
	if service.environment == nil || service.repository == nil {
		return changeErr
	}

	remoteName := strings.TrimSpace(options.RemoteName)
	if remoteName == "" {
		remoteName = defaultRemoteNameConstant
	}

	adoptionErr := service.adoptExistingBranchWorktree(ctx, worktreeAdoptionOptions{
		BranchName:          options.BranchName,
		RemoteName:          remoteName,
		CommitMessages:      options.CommitMessages,
		PublishBeforeChange: options.PublishBeforeChange,
	})
	if adoptionErr != nil {
		return adoptionErr
	}

	if options.RefetchRemoteAfterAdoption {
		if fetchErr := executeGit(ctx, service.environment.GitExecutor, service.repository.Path, []string{gitFetchSubcommandConstant, gitFetchPruneFlagConstant, remoteName}); fetchErr != nil {
			return fmt.Errorf(gitFetchFailureTemplateConstant, fetchErr)
		}
	}

	return options.Change()
}

func isBranchAlreadyUsedByWorktreeError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), gitBranchAlreadyUsedByWorktreeIndicator)
}

type worktreeAdoptionCommitMessageOptions struct {
	ConnectionSession  *llmclient.ConnectionSession
	LLMProxy           llmclient.LLMProxySelection
	Effort             string
	MaxTokens          int
	TimeoutSeconds     int
	ConnectionProfiles llmclient.ConnectionProfiles
	Client             llm.ChatClient
}

type listedWorktree struct {
	Path       string
	Commit     string
	BranchName string
	Locked     bool
	Prunable   bool
}

type worktreeStatus struct {
	Dirty bool
	Ahead bool
}

func worktreeAdoptionCommitMessageOptionsFromConfiguration(configuration CommitMessageConfiguration, noticeWriter io.Writer) worktreeAdoptionCommitMessageOptions {
	sanitized := configuration.Sanitize()
	return worktreeAdoptionCommitMessageOptions{
		ConnectionSession:  llmclient.NewConnectionSession(noticeWriter),
		LLMProxy:           sanitized.LLMProxy,
		Effort:             sanitized.Effort,
		MaxTokens:          sanitized.MaxTokens,
		TimeoutSeconds:     sanitized.TimeoutSeconds,
		ConnectionProfiles: sanitized.ConnectionProfiles,
	}
}

func worktreeAdoptionCommitMessageOptionsFromParameters(parameters map[string]any) (worktreeAdoptionCommitMessageOptions, error) {
	rawOptions, exists := parameters[taskOptionWorktreeCommitMessage]
	if !exists || rawOptions == nil {
		return worktreeAdoptionCommitMessageOptions{}, nil
	}
	typedOptions, ok := rawOptions.(worktreeAdoptionCommitMessageOptions)
	if !ok {
		return worktreeAdoptionCommitMessageOptions{}, fmt.Errorf("%s must be commit message options", taskOptionWorktreeCommitMessage)
	}
	return typedOptions, nil
}

func (service worktreeAdoptionService) adoptExistingBranchWorktree(ctx context.Context, options worktreeAdoptionOptions) error {
	if service.environment == nil || service.repository == nil {
		return nil
	}
	if service.environment.GitExecutor == nil {
		return ErrGitExecutorNotConfigured
	}

	branchName := strings.TrimSpace(options.BranchName)
	if branchName == "" {
		return nil
	}

	worktrees, listErr := listRepositoryWorktrees(ctx, service.environment.GitExecutor, service.repository.Path, branchName)
	if listErr != nil {
		return listErr
	}

	for worktreeIndex := range worktrees {
		candidate := worktrees[worktreeIndex]
		if candidate.BranchName != branchName {
			continue
		}
		if sameFilesystemPath(candidate.Path, service.repository.Path) {
			continue
		}
		if candidate.Locked {
			return fmt.Errorf(worktreeLockedFailureTemplate, branchName, candidate.Path)
		}
		if candidate.Prunable {
			if pruneErr := executeGit(ctx, service.environment.GitExecutor, service.repository.Path, []string{gitWorktreeSubcommandConstant, gitWorktreePruneSubcommandConstant}); pruneErr != nil {
				return fmt.Errorf(worktreeStalePruneFailureTemplate, branchName, candidate.Path, pruneErr)
			}
			service.environment.ReportRepositoryEvent(
				service.repository,
				shared.EventLevelInfo,
				shared.EventCodeWorktreeAdopt,
				worktreeAdoptPruneStaleMessage,
				map[string]string{"branch": branchName, "worktree": candidate.Path},
			)
			return nil
		}
		return service.adoptSiblingWorktree(ctx, candidate, options)
	}

	return nil
}

func listRepositoryWorktrees(ctx context.Context, executor shared.GitExecutor, repositoryPath string, branchName string) ([]listedWorktree, error) {
	result, listErr := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{gitWorktreeSubcommandConstant, gitWorktreeListSubcommandConstant, gitPorcelainFlagConstant, gitNullOutputFlagConstant},
		WorkingDirectory: repositoryPath,
	})
	if listErr != nil {
		return nil, fmt.Errorf(worktreeListFailureTemplate, branchName, listErr)
	}
	worktrees, parseError := parseListedWorktrees(result.StandardOutput)
	if parseError != nil {
		return nil, fmt.Errorf(worktreeListFailureTemplate, branchName, parseError)
	}
	return worktrees, nil
}

func parseListedWorktrees(output string) ([]listedWorktree, error) {
	if output != "" && !strings.HasSuffix(output, "\x00") {
		return nil, errors.New("worktree listing is not NUL terminated")
	}
	var worktrees []listedWorktree
	current := listedWorktree{}
	flush := func() {
		if current.Path != "" {
			worktrees = append(worktrees, current)
		}
		current = listedWorktree{}
	}
	for _, record := range strings.Split(output, "\x00") {
		if record == "" {
			flush()
			continue
		}
		name, value, hasValue := strings.Cut(record, " ")
		if name == "worktree" {
			if !hasValue || value == "" {
				return nil, errors.New("worktree listing has an empty path")
			}
			flush()
			current.Path = value
			continue
		}
		if current.Path == "" {
			return nil, errors.New("worktree listing has a field without its worktree path")
		}
		switch name {
		case "HEAD":
			current.Commit = value
		case "branch":
			current.BranchName = strings.TrimPrefix(value, gitBranchReferencePrefix)
		case "locked":
			current.Locked = true
		case "prunable":
			current.Prunable = true
		case "bare", "detached":
		default:
			return nil, fmt.Errorf("unsupported worktree listing field %q", name)
		}
	}
	flush()
	return worktrees, nil
}

func (service worktreeAdoptionService) adoptSiblingWorktree(ctx context.Context, worktree listedWorktree, options worktreeAdoptionOptions) error {
	branchName := strings.TrimSpace(options.BranchName)
	remoteName := strings.TrimSpace(options.RemoteName)
	if remoteName == "" {
		remoteName = defaultRemoteNameConstant
	}
	if protectErr := protectStrictSyncWorktree(ctx, worktree); protectErr != nil {
		return protectErr
	}

	service.environment.ReportRepositoryEvent(
		service.repository,
		shared.EventLevelInfo,
		shared.EventCodeWorktreeAdopt,
		worktreeAdoptDetectedMessage,
		map[string]string{"branch": branchName, "worktree": worktree.Path},
	)

	status, statusErr := inspectSiblingWorktreeStatus(ctx, service.environment.GitExecutor, worktree.Path)
	if statusErr != nil {
		return statusErr
	}

	pushed := false
	if status.Dirty {
		commitMessage, commitMessageErr := generateSiblingCommitMessage(ctx, service.environment.GitExecutor, worktree.Path, options.CommitMessages)
		if commitMessageErr != nil {
			return commitMessageErr
		}
		workStart, workStartErr := gitOutput(ctx, service.environment.GitExecutor, worktree.Path, nil, gitRevParseSubcommandConstant, gitVerifyFlagConstant, gitHeadReferenceConstant+gitCommitPeelSuffixConstant)
		if workStartErr != nil {
			return fmt.Errorf(worktreeCommitFailureTemplate, worktree.Path, workStartErr)
		}
		if commitErr := executeGit(ctx, service.environment.GitExecutor, worktree.Path, []string{gitCommitSubcommand, gitCommitMessageFlag, commitMessage}); commitErr != nil {
			return fmt.Errorf(worktreeCommitFailureTemplate, worktree.Path, commitErr)
		}
		if transaction, found := strictSyncTransactionFromContext(ctx); found {
			if registerErr := transaction.editEvidence.registerWorkCommits(ctx, service.environment.GitExecutor, worktree.Path, gitHeadReferenceConstant, strings.TrimSpace(workStart)); registerErr != nil {
				return fmt.Errorf(worktreeCommitFailureTemplate, worktree.Path, registerErr)
			}
		}
		service.environment.ReportRepositoryEvent(
			service.repository,
			shared.EventLevelInfo,
			shared.EventCodeWorktreeAdopt,
			worktreeAdoptCommitMessage,
			map[string]string{"branch": branchName, "worktree": worktree.Path},
		)
		if options.PublishBeforeChange {
			if pushErr := pushSiblingBranch(ctx, service.environment.GitExecutor, worktree.Path, remoteName, branchName); pushErr != nil {
				return pushErr
			}
			pushed = true
		}
	}

	if !status.Dirty && options.PublishBeforeChange {
		needsPush, needsPushErr := cleanSiblingBranchNeedsPush(ctx, service.environment.GitExecutor, worktree.Path, remoteName, branchName, status)
		if needsPushErr != nil {
			return needsPushErr
		}
		if needsPush {
			if pushErr := pushSiblingBranch(ctx, service.environment.GitExecutor, worktree.Path, remoteName, branchName); pushErr != nil {
				return pushErr
			}
			pushed = true
		}
	}

	if pushed {
		service.environment.ReportRepositoryEvent(
			service.repository,
			shared.EventLevelInfo,
			shared.EventCodeWorktreeAdopt,
			worktreeAdoptPushMessage,
			map[string]string{"branch": branchName, "remote": remoteName, "worktree": worktree.Path},
		)
	}

	mainWorktree, mainWorktreeErr := isMainWorktreePath(worktree.Path)
	if mainWorktreeErr != nil {
		return mainWorktreeErr
	}
	if mainWorktree {
		if detachErr := executeGit(ctx, service.environment.GitExecutor, worktree.Path, []string{gitSwitchSubcommandConstant, gitSwitchDetachFlagConstant}); detachErr != nil {
			return fmt.Errorf(worktreeDetachFailureTemplate, worktree.Path, detachErr)
		}
		service.environment.ReportRepositoryEvent(
			service.repository,
			shared.EventLevelInfo,
			shared.EventCodeWorktreeAdopt,
			worktreeAdoptDetachMessage,
			map[string]string{"branch": branchName, "worktree": worktree.Path},
		)
		return nil
	}

	if preparationErr := prepareSiblingWorktreeForRemoval(worktree.Path); preparationErr != nil {
		return fmt.Errorf(worktreeRemovalPreparationFailureTemplate, worktree.Path, preparationErr)
	}

	if removeErr := executeGit(ctx, service.environment.GitExecutor, service.repository.Path, []string{gitWorktreeSubcommandConstant, gitWorktreeRemoveSubcommandConstant, worktree.Path}); removeErr != nil {
		return fmt.Errorf(worktreeRemoveFailureTemplate, worktree.Path, removeErr)
	}
	service.environment.ReportRepositoryEvent(
		service.repository,
		shared.EventLevelInfo,
		shared.EventCodeWorktreeAdopt,
		worktreeAdoptRemoveMessage,
		map[string]string{"branch": branchName, "worktree": worktree.Path},
	)

	if pruneErr := executeGit(ctx, service.environment.GitExecutor, service.repository.Path, []string{gitWorktreeSubcommandConstant, gitWorktreePruneSubcommandConstant}); pruneErr != nil {
		return fmt.Errorf(worktreePruneFailureTemplate, worktree.Path, pruneErr)
	}
	service.environment.ReportRepositoryEvent(
		service.repository,
		shared.EventLevelInfo,
		shared.EventCodeWorktreeAdopt,
		worktreeAdoptPruneMessage,
		map[string]string{"branch": branchName, "worktree": worktree.Path},
	)

	return nil
}

func prepareSiblingWorktreeForRemoval(worktreePath string) error {
	return filepath.WalkDir(worktreePath, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf(worktreeDirectoryInspectionFailureTemplate, path, walkErr)
		}
		// WalkDir does not follow symlinks; leave them untouched so preparation
		// cannot change permissions outside the sibling worktree.
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			return nil
		}

		directoryInfo, infoErr := entry.Info()
		if infoErr != nil {
			return fmt.Errorf(worktreeDirectoryInspectionFailureTemplate, path, infoErr)
		}
		currentPermissions := directoryInfo.Mode().Perm()
		desiredPermissions := currentPermissions | worktreeDirectoryOwnerWriteExecute
		if desiredPermissions == currentPermissions {
			return nil
		}
		if chmodErr := os.Chmod(path, desiredPermissions); chmodErr != nil {
			return fmt.Errorf(worktreeDirectoryPermissionFailureTemplate, path, chmodErr)
		}
		return nil
	})
}

func isMainWorktreePath(worktreePath string) (bool, error) {
	metadataInfo, metadataErr := os.Stat(filepath.Join(worktreePath, ".git"))
	if metadataErr != nil {
		if os.IsNotExist(metadataErr) {
			return false, nil
		}
		return false, fmt.Errorf(worktreeKindInspectionFailureTemplate, worktreePath, metadataErr)
	}
	return metadataInfo.IsDir(), nil
}

func inspectSiblingWorktreeStatus(ctx context.Context, executor shared.GitExecutor, worktreePath string) (worktreeStatus, error) {
	result, statusErr := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{gitStatusSubcommand, gitPorcelainFlagConstant, gitPorcelainBranchFlagConstant},
		WorkingDirectory: worktreePath,
	})
	if statusErr != nil {
		return worktreeStatus{}, fmt.Errorf(worktreeStatusFailureTemplate, worktreePath, statusErr)
	}

	status := worktreeStatus{}
	lines := strings.Split(result.StandardOutput, "\n")
	for lineIndex := range lines {
		line := strings.TrimSpace(lines[lineIndex])
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, gitStatusBranchHeaderPrefix) {
			status.Ahead = strings.Contains(line, gitStatusAheadMarker)
			continue
		}
		status.Dirty = true
	}
	return status, nil
}

func cleanSiblingBranchNeedsPush(ctx context.Context, executor shared.GitExecutor, worktreePath string, remoteName string, branchName string, status worktreeStatus) (bool, error) {
	if status.Ahead {
		return true, nil
	}

	remoteReference := fmt.Sprintf("%s/%s", remoteName, branchName)
	remoteExists, remoteErr := remoteBranchReferenceExists(ctx, executor, worktreePath, remoteReference)
	if remoteErr != nil {
		return false, remoteErr
	}
	if !remoteExists {
		return true, nil
	}

	comparisonRange := fmt.Sprintf("%s..%s", remoteReference, branchName)
	result, countErr := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{gitRevListSubcommand, gitRevListCountFlag, comparisonRange},
		WorkingDirectory: worktreePath,
	})
	if countErr != nil {
		return false, fmt.Errorf(worktreePushInspectionFailureTemplate, branchName, remoteReference, worktreePath, countErr)
	}

	return strings.TrimSpace(result.StandardOutput) != "0", nil
}

func remoteBranchReferenceExists(ctx context.Context, executor shared.GitExecutor, worktreePath string, remoteReference string) (bool, error) {
	_, remoteErr := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{gitRevParseSubcommandConstant, gitVerifyFlagConstant, remoteReference},
		WorkingDirectory: worktreePath,
	})
	if remoteErr == nil {
		return true, nil
	}
	if isBranchMissingError(remoteErr) {
		return false, nil
	}
	return false, fmt.Errorf(worktreeRemoteInspectionFailureTemplate, remoteReference, worktreePath, remoteErr)
}

func generateSiblingCommitMessage(ctx context.Context, executor shared.GitExecutor, worktreePath string, options worktreeAdoptionCommitMessageOptions) (string, error) {
	if stageErr := executeGit(ctx, executor, worktreePath, []string{gitAddSubcommand, gitAddAllFlag}); stageErr != nil {
		return "", fmt.Errorf(worktreeStageFailureTemplate, worktreePath, stageErr)
	}

	client, clientErr := resolveCommitMessageClient(options)
	if clientErr != nil {
		return "", clientErr
	}

	generator := commitmsg.Generator{
		GitExecutor: executor,
		Client:      client,
	}
	result, generateErr := generator.Generate(ctx, commitmsg.Options{
		RepositoryPath: worktreePath,
		Source:         commitmsg.DiffSourceStaged,
		MaxTokens:      options.MaxTokens,
	})
	if generateErr != nil {
		return "", fmt.Errorf(worktreeMessageGenerationFailureTemplate, worktreePath, generateErr)
	}
	return result.Message, nil
}

func resolveCommitMessageClient(options worktreeAdoptionCommitMessageOptions) (llm.ChatClient, error) {
	if options.Client != nil {
		return options.Client, nil
	}
	timeout := worktreeAdoptionMessageTimeout(options)
	client, clientErr := llmclient.NewPrioritizedFactory(
		options.ConnectionProfiles,
		options.LLMProxy,
		llmclient.RuntimeConfig{
			Session:             options.ConnectionSession,
			Effort:              options.Effort,
			MaxCompletionTokens: options.MaxTokens,
			RequestTimeout:      timeout,
		},
		nil,
	)
	if clientErr != nil {
		return nil, fmt.Errorf(worktreeMessageClientFailureTemplate, clientErr)
	}
	return client, nil
}

func resolveMergeConflictResolutionClient(options worktreeAdoptionCommitMessageOptions) (llm.ChatClient, error) {
	if options.Client != nil {
		return options.Client, nil
	}
	timeout := worktreeAdoptionMessageTimeout(options)
	client, clientErr := llmclient.NewPrioritizedFactory(
		options.ConnectionProfiles,
		options.LLMProxy,
		llmclient.RuntimeConfig{
			Session:             options.ConnectionSession,
			Effort:              options.Effort,
			MaxCompletionTokens: options.MaxTokens,
			RequestTimeout:      timeout,
			RetryAttempts:       1,
		},
		nil,
	)
	if clientErr != nil {
		return nil, fmt.Errorf(worktreeMessageClientFailureTemplate, clientErr)
	}
	return client, nil
}

func worktreeAdoptionMessageTimeout(options worktreeAdoptionCommitMessageOptions) time.Duration {
	timeoutSeconds := options.TimeoutSeconds
	if timeoutSeconds <= 0 {
		timeoutSeconds = defaultCommitMessageTimeoutSeconds
	}
	return time.Duration(timeoutSeconds) * time.Second
}

func pushSiblingBranch(ctx context.Context, executor shared.GitExecutor, worktreePath string, remoteName string, branchName string) error {
	if pushErr := executeGit(ctx, executor, worktreePath, []string{gitPushSubcommand, gitPushSetUpstreamFlag, remoteName, branchName}); pushErr != nil {
		return fmt.Errorf(worktreePushFailureTemplate, branchName, worktreePath, pushErr)
	}
	return nil
}

func executeGit(ctx context.Context, executor shared.GitExecutor, workingDirectory string, arguments []string) error {
	return executeGitDetails(ctx, executor, execshell.CommandDetails{
		Arguments:        arguments,
		WorkingDirectory: workingDirectory,
	})
}

func executeGitDetails(ctx context.Context, executor shared.GitExecutor, details execshell.CommandDetails) error {
	mutationJournal, journalErr := prepareStrictSyncGitMutation(ctx, executor, details.WorkingDirectory, details.Arguments)
	if journalErr != nil {
		return journalErr
	}

	executionDetails := details
	executionArguments := details.Arguments
	transaction, strictSync := strictSyncTransactionFromContext(ctx)
	strictSyncPush := strictSync && !transaction.restoring && len(details.Arguments) > 0 && details.Arguments[0] == gitPushSubcommand
	if strictSyncPush && !strictSyncArgumentsContain(details.Arguments, gitPorcelainFlagConstant) {
		executionArguments = append(append([]string(nil), details.Arguments...), gitPorcelainFlagConstant)
	}
	executionDetails.Arguments = executionArguments
	result, executionErr := executor.ExecuteGit(ctx, executionDetails)
	if strictSyncPush {
		var commandFailure execshell.CommandFailedError
		if errors.As(executionErr, &commandFailure) {
			result = commandFailure.Result
		}
		published, publicationErr := strictSyncPushUpdatedRemote(result.StandardOutput)
		if publicationErr != nil && executionErr == nil {
			markStrictSyncPublished(ctx)
			return publicationErr
		}
		if published {
			markStrictSyncPublished(ctx)
		}
	}
	if executionErr != nil {
		return executionErr
	}
	return completeStrictSyncGitMutation(ctx, executor, mutationJournal)
}

func sameFilesystemPath(firstPath string, secondPath string) bool {
	firstInfo, firstInfoErr := os.Stat(firstPath)
	secondInfo, secondInfoErr := os.Stat(secondPath)
	if firstInfoErr == nil && secondInfoErr == nil {
		return os.SameFile(firstInfo, secondInfo)
	}

	normalizedFirst := normalizeFilesystemPath(firstPath)
	normalizedSecond := normalizeFilesystemPath(secondPath)
	if normalizedFirst == "" || normalizedSecond == "" {
		return firstPath == secondPath
	}
	return normalizedFirst == normalizedSecond
}

func normalizeFilesystemPath(path string) string {
	literalPath := path
	if literalPath == "" {
		return ""
	}
	absolutePath, absoluteErr := filepath.Abs(literalPath)
	if absoluteErr != nil {
		return filepath.Clean(literalPath)
	}
	return filepath.Clean(absolutePath)
}
