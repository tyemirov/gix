package branches

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"go.uber.org/zap"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/gitrepo"
	"github.com/tyemirov/gix/internal/repos/shared"
)

const (
	defaultRemoteNameConstant                = "origin"
	defaultPullRequestLimitConstant          = 100
	lsRemoteSubcommandConstant               = "ls-remote"
	headsFlagConstant                        = "--heads"
	pushSubcommandConstant                   = "push"
	deleteFlagConstant                       = "--delete"
	pullRequestSubcommandConstant            = "pr"
	listSubcommandConstant                   = "list"
	stateFlagConstant                        = "--state"
	closedStateConstant                      = "closed"
	jsonFlagConstant                         = "--json"
	headRefFieldConstant                     = "headRefName,headRefOid,headRepository"
	limitFlagConstant                        = "--limit"
	branchReferencePrefixConstant            = "refs/heads/"
	logMessageListingRemoteBranchesConstant  = "Listing remote branches"
	logMessageListingPullRequestsConstant    = "Listing closed pull request branches"
	logMessageDeletingRemoteBranchConstant   = "Deleting remote branch"
	logMessageSkippingMissingBranchConstant  = "Skipping branch (already gone)"
	logMessageDeletingLocalBranchConstant    = "Deleting local branch"
	logMessageRemoteDeletionFailedConstant   = "Remote branch deletion failed"
	logMessageDeletionSkippedByUserConstant  = "Skipping branch deletion (user declined)"
	logMessageDeletionPromptFailedConstant   = "Branch deletion confirmation failed"
	logFieldBranchNameConstant               = "branch"
	logFieldRemoteNameConstant               = "remote"
	logFieldWorkingDirectoryConstant         = "working_directory"
	logFieldPullRequestLimitConstant         = "pull_request_limit"
	remoteBranchesListErrorTemplateConstant  = "unable to list remote branches: %w"
	pullRequestListErrorTemplateConstant     = "unable to list closed pull requests: %w"
	remoteBranchParsingErrorTemplateConstant = "unable to parse remote branch list: %w"
	pullRequestDecodingErrorTemplateConstant = "unable to decode pull request response: %w"
	remoteNameRequiredMessageConstant        = "remote name must be provided"
	limitPositiveRequirementMessageConstant  = "pull request limit must be greater than zero"
	executorNotConfiguredMessageConstant     = "command executor not configured"
	branchDeletionPromptTemplateConstant     = "Delete pull request branch '%s' from remote '%s' and the local repository? [a/N/y] "
)

// CommandExecutor coordinates git and GitHub CLI invocations required for cleanup.
type CommandExecutor interface {
	ExecuteGit(executionContext context.Context, details execshell.CommandDetails) (execshell.ExecutionResult, error)
	ExecuteGitHubCLI(executionContext context.Context, details execshell.CommandDetails) (execshell.ExecutionResult, error)
}

// CleanupOptions describe the behavior of the branch cleanup routine.
type CleanupOptions struct {
	RemoteName       string
	PullRequestLimit int
	WorkingDirectory string
	AssumeYes        bool
}

// CleanupFailure captures details about a branch cleanup failure for reporting.
type CleanupFailure struct {
	BranchName          string
	PromptError         string
	RemoteDeletionError string
	LocalDeletionError  string
}

// CleanupSummary captures the cleanup outcomes for reporting.
type CleanupSummary struct {
	ClosedBranches   int
	DeletedBranches  int
	MissingBranches  int
	DeclinedBranches int
	FailedBranches   int
	Failures         []CleanupFailure
}

// Service orchestrates removal of remote and local branches tied to closed pull requests.
type Service struct {
	logger   *zap.Logger
	executor CommandExecutor
	prompter shared.ConfirmationPrompter
}

var (
	errRemoteNameRequired    = errors.New(remoteNameRequiredMessageConstant)
	errLimitMustBePositive   = errors.New(limitPositiveRequirementMessageConstant)
	errExecutorNotConfigured = errors.New(executorNotConfiguredMessageConstant)
)

// NewService constructs a Service instance.
func NewService(logger *zap.Logger, executor CommandExecutor, prompter shared.ConfirmationPrompter) (*Service, error) {
	if executor == nil {
		return nil, errExecutorNotConfigured
	}

	if logger == nil {
		logger = zap.NewNop()
	}

	return &Service{logger: logger, executor: executor, prompter: prompter}, nil
}

// Cleanup removes stale branches based on closed pull requests.
func (service *Service) Cleanup(executionContext context.Context, options CleanupOptions) (CleanupSummary, error) {
	trimmedRemoteName := strings.TrimSpace(options.RemoteName)
	if len(trimmedRemoteName) == 0 {
		return CleanupSummary{}, errRemoteNameRequired
	}

	if _, err := shared.NewRemoteName(trimmedRemoteName); err != nil {
		return CleanupSummary{}, fmt.Errorf("cleanup remote: %w", err)
	}

	if options.PullRequestLimit <= 0 {
		return CleanupSummary{}, errLimitMustBePositive
	}

	remoteBranches, remoteBranchesError := service.fetchRemoteBranches(executionContext, trimmedRemoteName, options.WorkingDirectory)
	if remoteBranchesError != nil {
		return CleanupSummary{}, fmt.Errorf(remoteBranchesListErrorTemplateConstant, remoteBranchesError)
	}

	repository, repositoryError := service.cleanupRepository(executionContext, trimmedRemoteName, options.WorkingDirectory)
	if repositoryError != nil {
		return CleanupSummary{}, repositoryError
	}
	defaultBranch, defaultError := service.cleanupDefaultBranch(executionContext, trimmedRemoteName, options.WorkingDirectory)
	if defaultError != nil {
		return CleanupSummary{}, defaultError
	}
	closedBranches, pullRequestsError := service.fetchClosedPullRequestBranches(executionContext, repository, options.PullRequestLimit, options.WorkingDirectory)
	if pullRequestsError != nil {
		return CleanupSummary{}, fmt.Errorf(pullRequestListErrorTemplateConstant, pullRequestsError)
	}

	confirmation := newBranchDeletionConfirmation(service.prompter, options.AssumeYes)
	summary := service.processBranches(executionContext, trimmedRemoteName, repository, defaultBranch, remoteBranches, closedBranches, confirmation, options)
	if err := executionContext.Err(); err != nil {
		return summary, err
	}
	return summary, nil
}

func (service *Service) fetchRemoteBranches(executionContext context.Context, remoteName string, workingDirectory string) (map[string]string, error) {
	service.logger.Info(logMessageListingRemoteBranchesConstant,
		zap.String(logFieldRemoteNameConstant, remoteName),
		zap.String(logFieldWorkingDirectoryConstant, workingDirectory),
	)

	commandDetails := execshell.CommandDetails{
		Arguments:        []string{lsRemoteSubcommandConstant, headsFlagConstant, remoteName},
		WorkingDirectory: workingDirectory,
	}

	executionResult, executionError := service.executor.ExecuteGit(executionContext, commandDetails)
	if executionError != nil {
		return nil, executionError
	}

	branchSet, parsingError := parseRemoteBranches(executionResult.StandardOutput)
	if parsingError != nil {
		return nil, parsingError
	}

	return branchSet, nil
}

func (service *Service) fetchClosedPullRequestBranches(executionContext context.Context, repository string, limit int, workingDirectory string) ([]cleanupPullRequest, error) {
	service.logger.Info(logMessageListingPullRequestsConstant,
		zap.Int(logFieldPullRequestLimitConstant, limit),
		zap.String(logFieldWorkingDirectoryConstant, workingDirectory),
	)

	limitArgument := strconv.Itoa(limit)

	commandDetails := execshell.CommandDetails{
		Arguments: []string{
			pullRequestSubcommandConstant,
			listSubcommandConstant,
			stateFlagConstant,
			closedStateConstant,
			jsonFlagConstant,
			headRefFieldConstant,
			"--repo", repository,
			limitFlagConstant,
			limitArgument,
		},
		WorkingDirectory: workingDirectory,
	}

	executionResult, executionError := service.executor.ExecuteGitHubCLI(executionContext, commandDetails)
	if executionError != nil {
		return nil, executionError
	}

	pullRequestBranches, decodingError := decodePullRequestBranches(executionResult.StandardOutput)
	if decodingError != nil {
		return nil, decodingError
	}

	return pullRequestBranches, nil
}

func (service *Service) processBranches(ctx context.Context, remoteName string, repository string, defaultBranch string, remoteBranches map[string]string, pullRequests []cleanupPullRequest, confirmation *branchDeletionConfirmation, options CleanupOptions) CleanupSummary {
	summary := CleanupSummary{}
	processed := make(map[string]struct{})
	for _, review := range pullRequests {
		if ctx.Err() != nil {
			break
		}
		branchName := review.HeadRefName
		remoteOID, exists := remoteBranches[branchName]
		if !exists {
			if !strings.EqualFold(review.HeadRepository.NameWithOwner, repository) {
				continue
			}
			if _, seen := processed[branchName]; seen {
				continue
			}
			processed[branchName] = struct{}{}
			summary.ClosedBranches++
			summary.MissingBranches++
			service.logger.Info(logMessageSkippingMissingBranchConstant, zap.String(logFieldBranchNameConstant, branchName), zap.String(logFieldRemoteNameConstant, remoteName))
			continue
		}
		if branchName == defaultBranch || !strings.EqualFold(review.HeadRepository.NameWithOwner, repository) || review.HeadRefOID != remoteOID {
			continue
		}
		if _, exists := processed[branchName]; exists {
			continue
		}
		processed[branchName] = struct{}{}
		summary.ClosedBranches++
		localOID, localError := service.cleanupLocalBranch(ctx, options.WorkingDirectory, branchName, remoteOID)
		if localError != nil {
			summary.FailedBranches++
			summary.Failures = append(summary.Failures, CleanupFailure{BranchName: branchName, LocalDeletionError: localError.Error()})
			continue
		}
		outcome := service.deleteRemoteAndLocalBranch(ctx, remoteName, branchName, remoteOID, localOID, confirmation, options)
		summary.DeletedBranches += outcome.deletedBranches
		summary.DeclinedBranches += outcome.declinedBranches
		summary.FailedBranches += outcome.failedBranches
		if outcome.failure != nil {
			summary.Failures = append(summary.Failures, *outcome.failure)
		}
	}
	return summary
}

func (service *Service) cleanupRepository(ctx context.Context, remote string, path string) (string, error) {
	var repositories [2]shared.OwnerRepository
	for index, arguments := range [][]string{{"remote", "get-url", "--all", remote}, {"remote", "get-url", "--push", "--all", remote}} {
		result, err := service.executor.ExecuteGit(ctx, execshell.CommandDetails{Arguments: arguments, WorkingDirectory: path})
		if err != nil {
			return "", fmt.Errorf("resolve cleanup destination for %q: %w", remote, err)
		}
		urls := strings.Fields(result.StandardOutput)
		if len(urls) != 1 {
			return "", fmt.Errorf("cleanup remote %q requires one fetch and one push URL", remote)
		}
		parsed, err := gitrepo.ParseRemoteURL(urls[0])
		if err != nil {
			return "", fmt.Errorf("parse cleanup destination for %q: %w", remote, err)
		}
		if !strings.EqualFold(parsed.Host, "github.com") {
			return "", fmt.Errorf("cleanup remote %q requires github.com", remote)
		}
		repository, err := shared.NewOwnerRepository(parsed.Owner + "/" + parsed.Repository)
		if err != nil {
			return "", fmt.Errorf("parse cleanup repository for %q: %w", remote, err)
		}
		repositories[index] = repository
	}
	if !strings.EqualFold(repositories[0].String(), repositories[1].String()) {
		return "", fmt.Errorf("cleanup remote %q has different fetch and push repositories", remote)
	}
	return repositories[1].String(), nil
}

func (service *Service) cleanupDefaultBranch(ctx context.Context, remote string, path string) (string, error) {
	result, err := service.executor.ExecuteGit(ctx, execshell.CommandDetails{Arguments: []string{"ls-remote", "--symref", remote, "HEAD"}, WorkingDirectory: path})
	if err != nil {
		return "", fmt.Errorf("resolve cleanup default branch: %w", err)
	}
	for _, line := range strings.Split(result.StandardOutput, "\n") {
		symbolic, name, found := strings.Cut(line, "\t")
		if found && name == "HEAD" {
			if branch, found := strings.CutPrefix(symbolic, "ref: "+branchReferencePrefixConstant); found && branch != "" {
				return branch, nil
			}
		}
	}
	return "", errors.New("cleanup remote has no symbolic default branch")
}

func (service *Service) cleanupLocalBranch(ctx context.Context, path string, branch string, expectedOID string) (string, error) {
	reference := branchReferencePrefixConstant + branch
	result, err := service.executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{"for-each-ref", "--sort=refname", "--count=1", "--format=%(refname)%00%(objectname)%00%(worktreepath)", reference},
		WorkingDirectory: path,
	})
	if err != nil {
		return "", fmt.Errorf("inspect local branch %q: %w", branch, err)
	}
	if result.StandardOutput == "" {
		return "", nil
	}
	fields := strings.SplitN(strings.TrimSuffix(result.StandardOutput, "\n"), "\x00", 3)
	if len(fields) != 3 || fields[0] == "" || fields[1] == "" {
		return "", fmt.Errorf("invalid local branch state for %q", branch)
	}
	if fields[0] != reference {
		return "", nil
	}
	if fields[2] != "" {
		return "", fmt.Errorf("preserve checked-out local branch %q", branch)
	}
	if fields[1] != expectedOID {
		return "", fmt.Errorf("preserve local branch %q whose tip differs from the reviewed remote tip", branch)
	}
	return fields[1], nil
}

type branchDeletionOutcome struct {
	deletedBranches  int
	declinedBranches int
	failedBranches   int
	failure          *CleanupFailure
}

func (service *Service) deleteRemoteAndLocalBranch(executionContext context.Context, remoteName string, branchName string, remoteOID string, localOID string, confirmation *branchDeletionConfirmation, options CleanupOptions) branchDeletionOutcome {
	outcome := branchDeletionOutcome{}
	failureDetails := CleanupFailure{BranchName: branchName}
	baseFields := []zap.Field{
		zap.String(logFieldBranchNameConstant, branchName),
		zap.String(logFieldRemoteNameConstant, remoteName),
		zap.String(logFieldWorkingDirectoryConstant, options.WorkingDirectory),
	}

	if confirmation != nil {
		allowed, confirmationError := confirmation.Confirm(branchName, remoteName)
		if confirmationError != nil {
			service.logger.Warn(logMessageDeletionPromptFailedConstant,
				append(baseFields, zap.Error(confirmationError))...,
			)
			failureDetails.PromptError = confirmationError.Error()
			outcome.failedBranches = 1
			outcome.failure = &failureDetails
			return outcome
		}
		if !allowed {
			service.logger.Info(logMessageDeletionSkippedByUserConstant, baseFields...)
			outcome.declinedBranches = 1
			return outcome
		}
	}

	service.logger.Info(logMessageDeletingRemoteBranchConstant, baseFields...)
	remoteReference := branchReferencePrefixConstant + branchName
	pushCommandDetails := execshell.CommandDetails{
		Arguments: []string{
			pushSubcommandConstant,
			"--force-with-lease=" + remoteReference + ":" + remoteOID,
			remoteName,
			deleteFlagConstant,
			remoteReference,
		},
		WorkingDirectory: options.WorkingDirectory,
	}

	if _, err := service.executor.ExecuteGit(executionContext, pushCommandDetails); err != nil {
		failureDetails.RemoteDeletionError = err.Error()
		outcome.failedBranches = 1
		outcome.failure = &failureDetails
		service.logger.Warn(logMessageRemoteDeletionFailedConstant, append(baseFields, zap.Error(err))...)
		return outcome
	}
	if localOID != "" {
		verifiedOID, err := service.cleanupLocalBranch(executionContext, options.WorkingDirectory, branchName, localOID)
		if err == nil && verifiedOID != localOID {
			err = fmt.Errorf("local branch %q changed after remote deletion", branchName)
		}
		if err == nil {
			service.logger.Info(logMessageDeletingLocalBranchConstant, baseFields...)
			_, err = service.executor.ExecuteGit(executionContext, execshell.CommandDetails{Arguments: []string{"branch", "-d", branchName}, WorkingDirectory: options.WorkingDirectory})
		}
		if err != nil {
			failureDetails.LocalDeletionError = err.Error()
			outcome.failedBranches = 1
			outcome.failure = &failureDetails
			return outcome
		}
	}

	outcome.deletedBranches = 1
	return outcome
}

func parseRemoteBranches(commandOutput string) (map[string]string, error) {
	branchSet := make(map[string]string)
	scanner := bufio.NewScanner(strings.NewReader(commandOutput))
	for scanner.Scan() {
		objectID, reference, separated := strings.Cut(scanner.Text(), "\t")
		branchName, isBranch := strings.CutPrefix(reference, branchReferencePrefixConstant)
		if !separated || !validCleanupOID(objectID) || !isBranch || branchName == "" || strings.ContainsAny(branchName, "\t\x00") {
			return nil, errors.New("invalid remote branch record")
		}
		branchSet[branchName] = objectID
	}

	if scanError := scanner.Err(); scanError != nil {
		return nil, fmt.Errorf(remoteBranchParsingErrorTemplateConstant, scanError)
	}

	return branchSet, nil
}

type cleanupPullRequest struct {
	HeadRefName    string `json:"headRefName"`
	HeadRefOID     string `json:"headRefOid"`
	HeadRepository struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"headRepository"`
}

func decodePullRequestBranches(output string) ([]cleanupPullRequest, error) {
	var payload []cleanupPullRequest
	if err := json.Unmarshal([]byte(output), &payload); err != nil {
		return nil, fmt.Errorf(pullRequestDecodingErrorTemplateConstant, err)
	}
	for _, review := range payload {
		if review.HeadRefName == "" || !validCleanupOID(review.HeadRefOID) {
			return nil, errors.New("pull request response is missing its head branch or commit")
		}
	}
	return payload, nil
}

func validCleanupOID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, digit := range value {
		if !strings.ContainsRune("0123456789abcdef", digit) {
			return false
		}
	}
	return true
}

type branchDeletionConfirmation struct {
	prompter   shared.ConfirmationPrompter
	assumeYes  bool
	confirmAll bool
}

func newBranchDeletionConfirmation(prompter shared.ConfirmationPrompter, assumeYes bool) *branchDeletionConfirmation {
	return &branchDeletionConfirmation{prompter: prompter, assumeYes: assumeYes}
}

func (confirmation *branchDeletionConfirmation) Confirm(branchName string, remoteName string) (bool, error) {
	if confirmation == nil || confirmation.assumeYes || confirmation.confirmAll || confirmation.prompter == nil {
		return true, nil
	}

	prompt := fmt.Sprintf(branchDeletionPromptTemplateConstant, branchName, remoteName)
	result, promptError := confirmation.prompter.Confirm(prompt)
	if promptError != nil {
		return false, promptError
	}
	if result.ApplyToAll {
		confirmation.confirmAll = true
	}
	return result.Confirmed, nil
}
