package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/repos/worktree"
)

const (
	gitStatusSubcommandConstant               = "status"
	gitStatusPorcelainV1FlagConstant          = "--porcelain=v1"
	gitNullTerminateFlagConstant              = "-z"
	gitStatusRecordSeparatorConstant          = "\x00"
	gitStatusPathSeparatorIndexConstant       = 2
	gitStatusPathStartIndexConstant           = 3
	gitStatusRenameCodeConstant               = 'R'
	gitStatusCopyCodeConstant                 = 'C'
	gitSymbolicRefSubcommandConstant          = "symbolic-ref"
	gitQuietFlagConstant                      = "--quiet"
	gitShortFlagConstant                      = "--short"
	gitHeadReferenceConstant                  = "HEAD"
	gitCheckoutSubcommandConstant             = "checkout"
	gitBranchSubcommandConstant               = "branch"
	gitDeleteFlagConstant                     = "--delete"
	gitForceFlagConstant                      = "--force"
	gitRemoteSubcommandConstant               = "remote"
	gitRemoteGetURLSubcommandConstant         = "get-url"
	gitRemoteSetURLSubcommandConstant         = "set-url"
	repositoryPathFieldNameConstant           = "repository_path"
	branchNameFieldNameConstant               = "branch_name"
	startPointFieldNameConstant               = "start_point"
	remoteNameFieldNameConstant               = "remote_name"
	remoteURLFieldNameConstant                = "remote_url"
	requiredValueMessageConstant              = "value required"
	executorNotConfiguredMessageConstant      = "git executor not configured"
	repositoryOperationErrorTemplateConstant  = "%s operation failed"
	repositoryOperationErrorWithCauseConstant = "%s operation failed: %s"
	invalidRepositoryInputTemplateConstant    = "%s: %s"
	cleanWorktreeOperationNameConstant        = RepositoryOperationName("CheckCleanWorktree")
	checkoutBranchOperationNameConstant       = RepositoryOperationName("CheckoutBranch")
	createBranchOperationNameConstant         = RepositoryOperationName("CreateBranch")
	deleteBranchOperationNameConstant         = RepositoryOperationName("DeleteBranch")
	currentBranchOperationNameConstant        = RepositoryOperationName("GetCurrentBranch")
	getRemoteURLOperationNameConstant         = RepositoryOperationName("GetRemoteURL")
	setRemoteURLOperationNameConstant         = RepositoryOperationName("SetRemoteURL")
	parseWorktreeStatusOperationConstant      = "parse NUL-delimited porcelain status"
)

// GitCommandExecutor exposes the subset of execshell functionality required by RepositoryManager.
type GitCommandExecutor interface {
	ExecuteGit(executionContext context.Context, details execshell.CommandDetails) (execshell.ExecutionResult, error)
}

// RepositoryManager coordinates Git operations through execshell.
type RepositoryManager struct {
	executor GitCommandExecutor
}

var (
	// ErrGitExecutorNotConfigured indicates the RepositoryManager was constructed without a git executor.
	ErrGitExecutorNotConfigured = errors.New(executorNotConfiguredMessageConstant)
)

// InvalidRepositoryInputError indicates validation failures for repository operations.
type InvalidRepositoryInputError struct {
	FieldName string
	Message   string
}

// Error describes the validation failure.
func (inputError InvalidRepositoryInputError) Error() string {
	return fmt.Sprintf(invalidRepositoryInputTemplateConstant, inputError.FieldName, inputError.Message)
}

// RepositoryOperationName captures descriptive names for repository operations.
type RepositoryOperationName string

// RepositoryOperationError wraps execution failures for git operations.
type RepositoryOperationError struct {
	Operation RepositoryOperationName
	Cause     error
}

// Error describes the repository operation failure.
func (operationError RepositoryOperationError) Error() string {
	if operationError.Cause == nil {
		return fmt.Sprintf(repositoryOperationErrorTemplateConstant, operationError.Operation)
	}
	return fmt.Sprintf(repositoryOperationErrorWithCauseConstant, operationError.Operation, operationError.Cause)
}

// Unwrap exposes the underlying error.
func (operationError RepositoryOperationError) Unwrap() error {
	return operationError.Cause
}

// NewRepositoryManager constructs a RepositoryManager for the provided executor.
func NewRepositoryManager(executor GitCommandExecutor) (*RepositoryManager, error) {
	if executor == nil {
		return nil, ErrGitExecutorNotConfigured
	}
	return &RepositoryManager{executor: executor}, nil
}

// CheckCleanWorktree returns true when the repository has no staged or unstaged changes.
func (manager *RepositoryManager) CheckCleanWorktree(executionContext context.Context, repositoryPath string) (bool, error) {
	result, statusError := worktree.CheckStatus(executionContext, manager, repositoryPath, nil)
	if statusError != nil {
		return false, statusError
	}
	return result.Clean(), nil
}

// WorktreeStatus returns the porcelain status entries for the repository.
func (manager *RepositoryManager) WorktreeStatus(executionContext context.Context, repositoryPath string) ([]string, error) {
	if strings.TrimSpace(repositoryPath) == "" {
		return nil, InvalidRepositoryInputError{FieldName: repositoryPathFieldNameConstant, Message: requiredValueMessageConstant}
	}

	commandDetails := execshell.CommandDetails{
		Arguments:        []string{gitStatusSubcommandConstant, gitStatusPorcelainV1FlagConstant, gitNullTerminateFlagConstant},
		WorkingDirectory: repositoryPath,
	}

	executionResult, executionError := manager.executor.ExecuteGit(executionContext, commandDetails)
	if executionError != nil {
		return nil, RepositoryOperationError{Operation: cleanWorktreeOperationNameConstant, Cause: executionError}
	}

	if executionResult.StandardOutput == "" {
		return nil, nil
	}

	entries, parseError := parseNULTerminatedPorcelainStatus(executionResult.StandardOutput)
	if parseError != nil {
		return nil, RepositoryOperationError{
			Operation: cleanWorktreeOperationNameConstant,
			Cause:     fmt.Errorf("%s: %w", parseWorktreeStatusOperationConstant, parseError),
		}
	}
	return entries, nil
}

func parseNULTerminatedPorcelainStatus(output string) ([]string, error) {
	if !strings.HasSuffix(output, gitStatusRecordSeparatorConstant) {
		return nil, errors.New("status output is not NUL terminated")
	}

	records := strings.Split(output, gitStatusRecordSeparatorConstant)
	records = records[:len(records)-1]
	entries := make([]string, 0, len(records))
	for recordIndex := 0; recordIndex < len(records); recordIndex++ {
		record := records[recordIndex]
		if len(record) <= gitStatusPathStartIndexConstant || record[gitStatusPathSeparatorIndexConstant] != ' ' {
			return nil, fmt.Errorf("record %d has invalid porcelain v1 shape", recordIndex+1)
		}

		statusCode := strings.TrimSpace(record[:gitStatusPathSeparatorIndexConstant])
		path := record[gitStatusPathStartIndexConstant:]
		if statusCode == "" || path == "" {
			return nil, fmt.Errorf("record %d is missing status or path", recordIndex+1)
		}

		entry := statusCode + " " + path
		if gitStatusRecordIsRenameOrCopy(record) {
			recordIndex++
			if recordIndex >= len(records) || records[recordIndex] == "" {
				return nil, fmt.Errorf("record %d is missing rename or copy source path", recordIndex)
			}
			entry += gitStatusRecordSeparatorConstant + records[recordIndex]
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func gitStatusRecordIsRenameOrCopy(record string) bool {
	return record[0] == gitStatusRenameCodeConstant || record[1] == gitStatusRenameCodeConstant ||
		record[0] == gitStatusCopyCodeConstant || record[1] == gitStatusCopyCodeConstant
}

// CheckoutBranch checks out an existing branch.
func (manager *RepositoryManager) CheckoutBranch(executionContext context.Context, repositoryPath string, branchName string) error {
	if strings.TrimSpace(repositoryPath) == "" {
		return InvalidRepositoryInputError{FieldName: repositoryPathFieldNameConstant, Message: requiredValueMessageConstant}
	}

	trimmedBranch := strings.TrimSpace(branchName)
	if len(trimmedBranch) == 0 {
		return InvalidRepositoryInputError{FieldName: branchNameFieldNameConstant, Message: requiredValueMessageConstant}
	}

	commandDetails := execshell.CommandDetails{
		Arguments:        []string{gitCheckoutSubcommandConstant, trimmedBranch},
		WorkingDirectory: repositoryPath,
	}

	_, executionError := manager.executor.ExecuteGit(executionContext, commandDetails)
	if executionError != nil {
		return RepositoryOperationError{Operation: checkoutBranchOperationNameConstant, Cause: executionError}
	}
	return nil
}

// CreateBranch creates a new branch optionally from a start point.
func (manager *RepositoryManager) CreateBranch(executionContext context.Context, repositoryPath string, branchName string, startPoint string) error {
	if strings.TrimSpace(repositoryPath) == "" {
		return InvalidRepositoryInputError{FieldName: repositoryPathFieldNameConstant, Message: requiredValueMessageConstant}
	}

	trimmedBranch := strings.TrimSpace(branchName)
	if len(trimmedBranch) == 0 {
		return InvalidRepositoryInputError{FieldName: branchNameFieldNameConstant, Message: requiredValueMessageConstant}
	}

	commandArguments := []string{gitBranchSubcommandConstant, trimmedBranch}
	trimmedStartPoint := strings.TrimSpace(startPoint)
	if len(trimmedStartPoint) > 0 {
		commandArguments = append(commandArguments, trimmedStartPoint)
	}

	commandDetails := execshell.CommandDetails{
		Arguments:        commandArguments,
		WorkingDirectory: repositoryPath,
	}

	_, executionError := manager.executor.ExecuteGit(executionContext, commandDetails)
	if executionError != nil {
		return RepositoryOperationError{Operation: createBranchOperationNameConstant, Cause: executionError}
	}
	return nil
}

// DeleteBranch removes a local branch. When forceDelete is true the deletion is forced.
func (manager *RepositoryManager) DeleteBranch(executionContext context.Context, repositoryPath string, branchName string, forceDelete bool) error {
	if strings.TrimSpace(repositoryPath) == "" {
		return InvalidRepositoryInputError{FieldName: repositoryPathFieldNameConstant, Message: requiredValueMessageConstant}
	}

	trimmedBranch := strings.TrimSpace(branchName)
	if len(trimmedBranch) == 0 {
		return InvalidRepositoryInputError{FieldName: branchNameFieldNameConstant, Message: requiredValueMessageConstant}
	}

	commandArguments := []string{gitBranchSubcommandConstant, gitDeleteFlagConstant}
	if forceDelete {
		commandArguments = append(commandArguments, gitForceFlagConstant)
	}
	commandArguments = append(commandArguments, trimmedBranch)

	commandDetails := execshell.CommandDetails{
		Arguments:        commandArguments,
		WorkingDirectory: repositoryPath,
	}

	_, executionError := manager.executor.ExecuteGit(executionContext, commandDetails)
	if executionError != nil {
		return RepositoryOperationError{Operation: deleteBranchOperationNameConstant, Cause: executionError}
	}
	return nil
}

// GetCurrentBranch resolves the current branch name.
func (manager *RepositoryManager) GetCurrentBranch(executionContext context.Context, repositoryPath string) (string, error) {
	if strings.TrimSpace(repositoryPath) == "" {
		return "", InvalidRepositoryInputError{FieldName: repositoryPathFieldNameConstant, Message: requiredValueMessageConstant}
	}

	commandDetails := execshell.CommandDetails{
		Arguments:        []string{gitSymbolicRefSubcommandConstant, gitQuietFlagConstant, gitShortFlagConstant, gitHeadReferenceConstant},
		WorkingDirectory: repositoryPath,
	}

	executionResult, executionError := manager.executor.ExecuteGit(executionContext, commandDetails)
	if executionError != nil {
		var commandFailure execshell.CommandFailedError
		if errors.As(executionError, &commandFailure) && commandFailure.Result.ExitCode == 1 {
			return gitHeadReferenceConstant, nil
		}
		return "", RepositoryOperationError{Operation: currentBranchOperationNameConstant, Cause: executionError}
	}
	branchName := strings.TrimSpace(executionResult.StandardOutput)
	if branchName == "" {
		return "", RepositoryOperationError{Operation: currentBranchOperationNameConstant, Cause: errors.New("symbolic HEAD did not report a branch")}
	}
	return branchName, nil
}

// GetRemoteURL returns the configured remote URL for the given remote name.
func (manager *RepositoryManager) GetRemoteURL(executionContext context.Context, repositoryPath string, remoteName string) (string, error) {
	if strings.TrimSpace(repositoryPath) == "" {
		return "", InvalidRepositoryInputError{FieldName: repositoryPathFieldNameConstant, Message: requiredValueMessageConstant}
	}

	trimmedRemote := strings.TrimSpace(remoteName)
	if len(trimmedRemote) == 0 {
		return "", InvalidRepositoryInputError{FieldName: remoteNameFieldNameConstant, Message: requiredValueMessageConstant}
	}

	commandDetails := execshell.CommandDetails{
		Arguments:        []string{gitRemoteSubcommandConstant, gitRemoteGetURLSubcommandConstant, trimmedRemote},
		WorkingDirectory: repositoryPath,
	}

	executionResult, executionError := manager.executor.ExecuteGit(executionContext, commandDetails)
	if executionError != nil {
		return "", RepositoryOperationError{Operation: getRemoteURLOperationNameConstant, Cause: executionError}
	}

	return strings.TrimSpace(executionResult.StandardOutput), nil
}

// SetRemoteURL sets the remote URL for a remote.
func (manager *RepositoryManager) SetRemoteURL(executionContext context.Context, repositoryPath string, remoteName string, remoteURL string) error {
	if strings.TrimSpace(repositoryPath) == "" {
		return InvalidRepositoryInputError{FieldName: repositoryPathFieldNameConstant, Message: requiredValueMessageConstant}
	}

	trimmedRemote := strings.TrimSpace(remoteName)
	if len(trimmedRemote) == 0 {
		return InvalidRepositoryInputError{FieldName: remoteNameFieldNameConstant, Message: requiredValueMessageConstant}
	}

	trimmedRemoteURL := strings.TrimSpace(remoteURL)
	if len(trimmedRemoteURL) == 0 {
		return InvalidRepositoryInputError{FieldName: remoteURLFieldNameConstant, Message: requiredValueMessageConstant}
	}

	commandDetails := execshell.CommandDetails{
		Arguments:        []string{gitRemoteSubcommandConstant, gitRemoteSetURLSubcommandConstant, trimmedRemote, trimmedRemoteURL},
		WorkingDirectory: repositoryPath,
	}

	_, executionError := manager.executor.ExecuteGit(executionContext, commandDetails)
	if executionError != nil {
		return RepositoryOperationError{Operation: setRemoteURLOperationNameConstant, Cause: executionError}
	}
	return nil
}
