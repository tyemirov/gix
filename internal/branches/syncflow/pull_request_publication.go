package syncflow

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/tyemirov/gix/internal/githubcli"
	"github.com/tyemirov/gix/internal/repos/shared"
	"github.com/tyemirov/gix/internal/workflow"
)

const (
	strictSyncPullRequestCreateAttempts = 2
	strictSyncPullRequestRetryMessage   = "retrying pull request creation for %q into %q after a GitHub internal error"
	strictSyncPullRequestFoundMessage   = "confirmed open pull request #%d for %q into %q"
	strictSyncPullRequestLookupError    = "verify open pull request in %s from %q into %q: %w"
)

func openPullRequestPublication(pullRequest githubcli.PullRequest) (strictSyncReviewPublication, error) {
	link, err := pullRequest.WebURL()
	if err != nil {
		return strictSyncReviewPublication{}, fmt.Errorf("read link for pull request #%d: %w", pullRequest.Number, err)
	}
	return strictSyncReviewPublication{status: strictSyncPullRequestConfirmed, pullRequestURL: link}, nil
}

func createPullRequest(ctx context.Context, environment *workflow.Environment, repository *workflow.RepositoryState, options githubcli.PullRequestCreateOptions) (strictSyncReviewPublication, error) {
	branchPublication := strictSyncReviewPublication{status: strictSyncBranchPublished}
	client := environment.GitHubClient
	if client == nil {
		return branchPublication, errors.New(strictSyncMissingGitHubClientMessage)
	}

	var createErr error
	for attempt := range strictSyncPullRequestCreateAttempts {
		if ctx.Err() != nil {
			break
		}
		pullRequestURL, attemptErr := client.CreatePullRequest(ctx, options)
		if attemptErr == nil {
			markStrictSyncPublished(ctx)
			return strictSyncReviewPublication{status: strictSyncPullRequestCreated, pullRequestURL: pullRequestURL}, nil
		}
		// A successful create command has already published the review, even if its result cannot be decoded.
		var responseErr githubcli.ResponseDecodingError
		if errors.As(attemptErr, &responseErr) {
			markStrictSyncPublished(ctx)
			return branchPublication, errors.Join(createErr, attemptErr)
		}
		if attempt == 0 && !githubcli.IsPullRequestCreateInternalError(attemptErr) {
			return branchPublication, attemptErr
		}
		createErr = errors.Join(createErr, attemptErr)
		if ctx.Err() != nil {
			break
		}
		pullRequest, lookupErr := client.FindOpenPullRequest(ctx, options.Repository, options.Base, options.Head)
		if lookupErr != nil {
			return branchPublication, errors.Join(createErr, fmt.Errorf(strictSyncPullRequestLookupError, options.Repository, options.Head, options.Base, lookupErr))
		}
		if pullRequest != nil {
			markStrictSyncPublished(ctx)
			environment.ReportRepositoryEvent(repository, shared.EventLevelInfo, shared.EventCodeSyncPullRequestConfirmed,
				fmt.Sprintf(strictSyncPullRequestFoundMessage, pullRequest.Number, options.Head, options.Base),
				map[string]string{"head": options.Head, "base": options.Base, "pull_request": strconv.Itoa(pullRequest.Number)})
			return openPullRequestPublication(*pullRequest)
		}
		if attempt == 0 && ctx.Err() == nil {
			environment.ReportRepositoryEvent(repository, shared.EventLevelWarn, shared.EventCodeSyncPullRequestRetry,
				fmt.Sprintf(strictSyncPullRequestRetryMessage, options.Head, options.Base),
				map[string]string{"head": options.Head, "base": options.Base})
		}
	}
	return branchPublication, errors.Join(createErr, context.Cause(ctx))
}
