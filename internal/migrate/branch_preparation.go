package migrate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/tyemirov/gix/internal/execshell"
)

const (
	localBranchVerificationErrorTemplateConstant  = "default branch local verification failed: %w"
	localBranchCreationErrorTemplateConstant      = "default branch local creation failed: %w"
	localCheckoutErrorTemplateConstant            = "default branch checkout failed: %w"
	remoteBranchVerificationErrorTemplateConstant = "default branch remote verification failed: %w"
	remoteBranchCreationErrorTemplateConstant     = "default branch remote creation failed: %w"
	gitShowRefCommandNameConstant                 = "show-ref"
	gitShowRefVerifyFlagConstant                  = "--verify"
	gitShowRefQuietFlagConstant                   = "--quiet"
	gitHeadsReferencePrefixConstant               = "refs/heads/"
	gitLSRemoteCommandNameConstant                = "ls-remote"
	gitHeadsFlagConstant                          = "--heads"
	gitTerminalPromptEnvironmentNameConstant      = "GIT_TERMINAL_PROMPT"
	gitTerminalPromptDisableValueConstant         = "0"
	gitRevParseShallowRepositoryFlagConstant      = "--is-shallow-repository"
	gitShallowRepositoryValueConstant             = "true"
	gitCompleteRepositoryValueConstant            = "false"
)

func prepareTargetBranch(executionContext context.Context, manager RepositoryManager, executor CommandExecutor, options MigrationOptions) (*remoteBranchTips, error) {
	targetBranch := strings.TrimSpace(string(options.TargetBranch))
	sourceBranch := strings.TrimSpace(string(options.SourceBranch))
	if options.PushUpdates {
		published, lookupError := remoteTargetBranchExists(executionContext, executor, options.RepositoryPath, options.RepositoryRemoteName, targetBranch)
		if lookupError != nil {
			return nil, fmt.Errorf(remoteBranchVerificationErrorTemplateConstant, lookupError)
		}
		if published {
			return preparePublishedTarget(executionContext, manager, executor, options)
		}
	}
	if ensureLocalError := ensureLocalTargetBranch(executionContext, manager, executor, options.RepositoryPath, targetBranch, sourceBranch); ensureLocalError != nil {
		return nil, ensureLocalError
	}
	if checkoutError := manager.CheckoutBranch(executionContext, options.RepositoryPath, targetBranch); checkoutError != nil {
		return nil, fmt.Errorf(localCheckoutErrorTemplateConstant, checkoutError)
	}
	if !options.PushUpdates {
		return nil, nil
	}
	return nil, createRemoteTargetBranch(executionContext, executor, options.RepositoryPath, options.RepositoryRemoteName, targetBranch)
}

// Use published history for an existing destination. The source checkout may
// be stale or contain work that the user has never published.
func preparePublishedTarget(executionContext context.Context, manager RepositoryManager, executor CommandExecutor, options MigrationOptions) (*remoteBranchTips, error) {
	if historyError := requireCompleteHistory(executionContext, executor, options.RepositoryPath); historyError != nil {
		return nil, historyError
	}
	tips, fetchError := fetchRemoteBranchTips(executionContext, executor, options)
	if fetchError != nil {
		return nil, fetchError
	}
	selected := tips.target
	if tips.target != tips.source {
		behind, ancestryError := isAncestor(executionContext, executor, options.RepositoryPath, string(tips.target), string(tips.source))
		if ancestryError != nil {
			return nil, ancestryError
		}
		if behind {
			selected = tips.source
		}
	}
	if checkoutError := checkoutPublishedTarget(executionContext, manager, executor, options, selected); checkoutError != nil {
		return nil, checkoutError
	}
	if selected == tips.target {
		return &tips, nil
	}
	destination := gitHeadsReferencePrefixConstant + string(options.TargetBranch)
	_, pushError := executor.ExecuteGit(executionContext, execshell.CommandDetails{
		Arguments:            []string{gitPushCommandNameConstant, options.RepositoryRemoteName, string(selected) + ":" + destination},
		WorkingDirectory:     options.RepositoryPath,
		EnvironmentVariables: map[string]string{gitTerminalPromptEnvironmentNameConstant: gitTerminalPromptDisableValueConstant},
	})
	if pushError != nil {
		return nil, fmt.Errorf("fast-forward remote target %s: %w", options.TargetBranch, pushError)
	}
	updated, verificationError := fetchRemoteBranchTips(executionContext, executor, options)
	if verificationError != nil {
		return nil, verificationError
	}
	if updated.target != selected || updated.source != tips.source {
		return nil, fmt.Errorf("remote branches %s and %s changed during promotion, retry with the current tips", options.SourceBranch, options.TargetBranch)
	}
	return &updated, nil
}

// A shallow clone cuts parent links, so a target behind the source looks
// diverged and the stale target would become the default.
func requireCompleteHistory(executionContext context.Context, executor CommandExecutor, repositoryPath string) error {
	result, inspectionError := executor.ExecuteGit(executionContext, execshell.CommandDetails{
		Arguments:        []string{gitRevParseCommandNameConstant, gitRevParseShallowRepositoryFlagConstant},
		WorkingDirectory: repositoryPath,
	})
	if inspectionError != nil {
		return fmt.Errorf("inspect history depth of %s: %w", repositoryPath, inspectionError)
	}
	switch historyDepth := strings.TrimSpace(result.StandardOutput); historyDepth {
	case gitCompleteRepositoryValueConstant:
		return nil
	case gitShallowRepositoryValueConstant:
		return fmt.Errorf("repository %s is a shallow clone, fetch its complete history before promotion", repositoryPath)
	default:
		return fmt.Errorf("inspect history depth of %s: unexpected output %q", repositoryPath, historyDepth)
	}
}

func checkoutPublishedTarget(executionContext context.Context, manager RepositoryManager, executor CommandExecutor, options MigrationOptions, selected commitOID) error {
	target := string(options.TargetBranch)
	repository := options.RepositoryPath
	exists, lookupError := localBranchExists(executionContext, executor, repository, target)
	if lookupError != nil {
		return fmt.Errorf(localBranchVerificationErrorTemplateConstant, lookupError)
	}
	if exists {
		// A merge of an older tip into an ahead branch reports success. Reject
		// that case before checkout so a later workflow push cannot leak commits.
		contained, ancestryError := isAncestor(executionContext, executor, repository, gitHeadsReferencePrefixConstant+target, string(selected))
		if ancestryError != nil {
			return ancestryError
		}
		if !contained {
			return fmt.Errorf("local target %s has commits outside the selected published history, reconcile it before promotion", target)
		}
	} else if creationError := manager.CreateBranch(executionContext, repository, target, string(selected)); creationError != nil {
		return fmt.Errorf(localBranchCreationErrorTemplateConstant, creationError)
	}
	if checkoutError := manager.CheckoutBranch(executionContext, repository, target); checkoutError != nil {
		return fmt.Errorf(localCheckoutErrorTemplateConstant, checkoutError)
	}
	if exists {
		if _, mergeError := executor.ExecuteGit(executionContext, execshell.CommandDetails{
			Arguments:        []string{"merge", "--ff-only", "--no-autostash", string(selected)},
			WorkingDirectory: repository,
		}); mergeError != nil {
			return fmt.Errorf("fast-forward local target %s: %w", target, mergeError)
		}
	}
	checkedOut, verificationError := resolveRemoteBranchCommit(executionContext, executor, repository, "HEAD")
	if verificationError != nil {
		return verificationError
	}
	if checkedOut != selected {
		return fmt.Errorf("local target %s changed during promotion", target)
	}
	return nil
}

func ensureLocalTargetBranch(executionContext context.Context, manager RepositoryManager, executor CommandExecutor, repositoryPath string, branchName string, sourceBranch string) error {
	exists, existsError := localBranchExists(executionContext, executor, repositoryPath, branchName)
	if existsError != nil {
		return fmt.Errorf(localBranchVerificationErrorTemplateConstant, existsError)
	}
	if exists {
		return nil
	}
	if creationError := manager.CreateBranch(executionContext, repositoryPath, branchName, sourceBranch); creationError != nil {
		return fmt.Errorf(localBranchCreationErrorTemplateConstant, creationError)
	}
	return nil
}

func localBranchExists(executionContext context.Context, executor CommandExecutor, repositoryPath string, branchName string) (bool, error) {
	reference := fmt.Sprintf("%s%s", gitHeadsReferencePrefixConstant, strings.TrimSpace(branchName))
	_, executionError := executor.ExecuteGit(executionContext, execshell.CommandDetails{
		Arguments:        []string{gitShowRefCommandNameConstant, gitShowRefVerifyFlagConstant, gitShowRefQuietFlagConstant, reference},
		WorkingDirectory: repositoryPath,
	})
	if executionError != nil {
		var commandFailure execshell.CommandFailedError
		if errors.As(executionError, &commandFailure) && commandFailure.Result.ExitCode == 1 {
			return false, nil
		}
		return false, executionError
	}
	return true, nil
}

func createRemoteTargetBranch(executionContext context.Context, executor CommandExecutor, repositoryPath string, remoteName string, branchName string) error {
	pushArguments := []string{gitPushCommandNameConstant, remoteName, fmt.Sprintf("%s:%s", branchName, branchName)}
	_, pushError := executor.ExecuteGit(executionContext, execshell.CommandDetails{
		Arguments:            pushArguments,
		WorkingDirectory:     repositoryPath,
		EnvironmentVariables: map[string]string{gitTerminalPromptEnvironmentNameConstant: gitTerminalPromptDisableValueConstant},
	})
	if pushError != nil {
		if shouldIgnoreRemotePushError(pushError) {
			return nil
		}
		return fmt.Errorf(remoteBranchCreationErrorTemplateConstant, pushError)
	}
	return nil
}

func remoteTargetBranchExists(executionContext context.Context, executor CommandExecutor, repositoryPath string, remoteName string, branchName string) (bool, error) {
	result, executionError := executor.ExecuteGit(executionContext, execshell.CommandDetails{
		Arguments:        []string{gitLSRemoteCommandNameConstant, gitHeadsFlagConstant, remoteName, gitHeadsReferencePrefixConstant + strings.TrimSpace(branchName)},
		WorkingDirectory: repositoryPath,
	})
	if executionError != nil {
		return false, executionError
	}
	return strings.TrimSpace(result.StandardOutput) != "", nil
}

func shouldIgnoreRemotePushError(err error) bool {
	var commandFailure execshell.CommandFailedError
	if !errors.As(err, &commandFailure) {
		return false
	}
	if commandFailure.Result.ExitCode == 128 {
		normalized := strings.ToLower(strings.TrimSpace(commandFailure.Result.StandardError))
		if len(normalized) == 0 {
			normalized = strings.ToLower(strings.TrimSpace(commandFailure.Error()))
		}
		if strings.Contains(normalized, "could not read from remote repository") {
			return true
		}
		if strings.Contains(normalized, "not a git repository") {
			return true
		}
	}
	return false
}
