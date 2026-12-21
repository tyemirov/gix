package migrate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/tyemirov/gix/internal/execshell"
)

const (
	gitFetchCommandNameConstant                 = "fetch"
	gitFetchNoTagsFlagConstant                  = "--no-tags"
	gitMergeBaseCommandNameConstant             = "merge-base"
	gitMergeBaseIsAncestorFlagConstant          = "--is-ancestor"
	gitDiffCommandNameConstant                  = "diff"
	gitDiffQuietFlagConstant                    = "--quiet"
	gitRevParseCommandNameConstant              = "rev-parse"
	gitRevParseVerifyFlagConstant               = "--verify"
	gitEndOfOptionsFlagConstant                 = "--end-of-options"
	gitCommitPeelSuffixConstant                 = "^{commit}"
	gitRemoteTrackingReferenceTemplateConstant  = "refs/remotes/%s/%s"
	gitFetchRemoteBranchRefspecTemplateConstant = "+refs/heads/%s:refs/remotes/%s/%s"
	remoteBranchFetchErrorTemplateConstant      = "unable to fetch remote source and target branches: %w"
	remoteBranchCommitErrorTemplateConstant     = "unable to resolve remote branch %q commit: %w"
	remoteBranchCommitInvalidTemplateConstant   = "remote branch %q returned invalid commit %q"
	sourceChangeSafetyErrorTemplateConstant     = "unable to verify source branch changes: %w"
	sha1CommitOIDLengthConstant                 = 40
	sha256CommitOIDLengthConstant               = 64
)

type commitOID string

type sourceDeletionSafety struct {
	SourceCommit         commitOID
	LocalSourceCommit    commitOID
	SourceChangesMissing bool
}

func verifyRemoteSourceDeletionSafety(executionContext context.Context, executor CommandExecutor, options MigrationOptions) (sourceDeletionSafety, error) {
	tips, fetchError := fetchRemoteBranchTips(executionContext, executor, options)
	if fetchError != nil {
		return sourceDeletionSafety{}, fetchError
	}
	return checkSourceTips(executionContext, executor, options, tips)
}

func checkSourceTips(executionContext context.Context, executor CommandExecutor, options MigrationOptions, tips remoteBranchTips) (sourceDeletionSafety, error) {
	sourceBranch := strings.TrimSpace(string(options.SourceBranch))
	sourceCommit, targetCommit := tips.source, tips.target
	sourceChangesMissing, sourceChangesError := sourceChangesMissingBetweenReferences(
		executionContext,
		executor,
		options.RepositoryPath,
		string(sourceCommit),
		string(targetCommit),
	)
	if sourceChangesError != nil {
		return sourceDeletionSafety{}, sourceChangesError
	}

	verified := sourceDeletionSafety{SourceCommit: sourceCommit, SourceChangesMissing: sourceChangesMissing}
	localSourceExists, lookupError := localBranchExists(executionContext, executor, options.RepositoryPath, sourceBranch)
	if lookupError != nil {
		return sourceDeletionSafety{}, fmt.Errorf("inspect local source %s: %w", sourceBranch, lookupError)
	}
	if !localSourceExists {
		// A remote-only source has no matching local tip to authorize deletion.
		return verified, nil
	}
	localSourceCommit, localError := resolveRemoteBranchCommit(executionContext, executor, options.RepositoryPath, gitHeadsReferencePrefixConstant+sourceBranch)
	if localError != nil {
		return sourceDeletionSafety{}, localError
	}
	verified.LocalSourceCommit = localSourceCommit
	if localSourceCommit != sourceCommit {
		localChangesMissing, comparisonError := sourceChangesMissingBetweenReferences(executionContext, executor, options.RepositoryPath, string(localSourceCommit), string(targetCommit))
		if comparisonError != nil {
			return sourceDeletionSafety{}, comparisonError
		}
		verified.SourceChangesMissing = sourceChangesMissing || localChangesMissing
	}
	return verified, nil
}

type remoteBranchTips struct {
	source commitOID
	target commitOID
}

func fetchRemoteBranchTips(executionContext context.Context, executor CommandExecutor, options MigrationOptions) (remoteBranchTips, error) {
	remoteName := strings.TrimSpace(options.RepositoryRemoteName)
	sourceBranch := strings.TrimSpace(string(options.SourceBranch))
	targetBranch := strings.TrimSpace(string(options.TargetBranch))
	fetchArguments := []string{
		gitFetchCommandNameConstant,
		gitFetchNoTagsFlagConstant,
		remoteName,
		fmt.Sprintf(gitFetchRemoteBranchRefspecTemplateConstant, sourceBranch, remoteName, sourceBranch),
		fmt.Sprintf(gitFetchRemoteBranchRefspecTemplateConstant, targetBranch, remoteName, targetBranch),
	}
	if _, fetchError := executor.ExecuteGit(executionContext, execshell.CommandDetails{
		Arguments:        fetchArguments,
		WorkingDirectory: options.RepositoryPath,
	}); fetchError != nil {
		return remoteBranchTips{}, fmt.Errorf(remoteBranchFetchErrorTemplateConstant, fetchError)
	}

	sourceReference := fmt.Sprintf(gitRemoteTrackingReferenceTemplateConstant, remoteName, sourceBranch)
	targetReference := fmt.Sprintf(gitRemoteTrackingReferenceTemplateConstant, remoteName, targetBranch)
	sourceCommit, sourceCommitError := resolveRemoteBranchCommit(executionContext, executor, options.RepositoryPath, sourceReference)
	if sourceCommitError != nil {
		return remoteBranchTips{}, sourceCommitError
	}
	targetCommit, targetCommitError := resolveRemoteBranchCommit(executionContext, executor, options.RepositoryPath, targetReference)
	if targetCommitError != nil {
		return remoteBranchTips{}, targetCommitError
	}
	return remoteBranchTips{source: sourceCommit, target: targetCommit}, nil
}

func resolveRemoteBranchCommit(executionContext context.Context, executor CommandExecutor, repositoryPath string, reference string) (commitOID, error) {
	result, resolveError := executor.ExecuteGit(executionContext, execshell.CommandDetails{
		Arguments: []string{
			gitRevParseCommandNameConstant,
			gitRevParseVerifyFlagConstant,
			gitEndOfOptionsFlagConstant,
			reference + gitCommitPeelSuffixConstant,
		},
		WorkingDirectory: repositoryPath,
	})
	if resolveError != nil {
		return "", fmt.Errorf(remoteBranchCommitErrorTemplateConstant, reference, resolveError)
	}

	commit, commitError := newCommitOID(result.StandardOutput)
	if commitError != nil {
		return "", fmt.Errorf(remoteBranchCommitInvalidTemplateConstant, reference, strings.TrimSpace(result.StandardOutput))
	}
	return commit, nil
}

func newCommitOID(value string) (commitOID, error) {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) != sha1CommitOIDLengthConstant && len(trimmed) != sha256CommitOIDLengthConstant {
		return "", errors.New("commit OID has an invalid length")
	}
	for _, character := range trimmed {
		if !unicode.Is(unicode.ASCII_Hex_Digit, character) {
			return "", errors.New("commit OID contains a non-hexadecimal character")
		}
	}
	return commitOID(strings.ToLower(trimmed)), nil
}

func sourceChangesMissingBetweenReferences(
	executionContext context.Context,
	executor CommandExecutor,
	repositoryPath string,
	sourceReference string,
	targetReference string,
) (bool, error) {
	contained, ancestryError := isAncestor(executionContext, executor, repositoryPath, sourceReference, targetReference)
	if ancestryError != nil {
		return false, fmt.Errorf(sourceChangeSafetyErrorTemplateConstant, ancestryError)
	}
	if contained {
		return false, nil
	}

	diffArguments := []string{
		gitDiffCommandNameConstant,
		gitDiffQuietFlagConstant,
		sourceReference,
		targetReference,
	}
	_, diffError := executor.ExecuteGit(executionContext, execshell.CommandDetails{
		Arguments:        diffArguments,
		WorkingDirectory: repositoryPath,
	})
	if diffError == nil {
		return false, nil
	}
	if isGitDifferenceResult(diffError) {
		return true, nil
	}
	return false, fmt.Errorf(sourceChangeSafetyErrorTemplateConstant, diffError)
}

func isAncestor(executionContext context.Context, executor CommandExecutor, repositoryPath, ancestor, descendant string) (bool, error) {
	_, ancestryError := executor.ExecuteGit(executionContext, execshell.CommandDetails{
		Arguments:        []string{gitMergeBaseCommandNameConstant, gitMergeBaseIsAncestorFlagConstant, ancestor, descendant},
		WorkingDirectory: repositoryPath,
	})
	if isGitDifferenceResult(ancestryError) {
		return false, nil
	}
	if ancestryError != nil {
		return false, fmt.Errorf("check ancestry of %s and %s: %w", ancestor, descendant, ancestryError)
	}
	return true, nil
}

func isGitDifferenceResult(executionError error) bool {
	var commandFailure execshell.CommandFailedError
	return errors.As(executionError, &commandFailure) && commandFailure.Result.ExitCode == 1
}
