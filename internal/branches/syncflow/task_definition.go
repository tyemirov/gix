package syncflow

import (
	"io"

	"github.com/tyemirov/gix/internal/workflow"
)

// SyncTaskOptions specifies how an entry point invokes transactional sync.
type SyncTaskOptions struct {
	Branch           string
	ConfiguredBranch string
	Remote           string
	RequireClean     bool
	Stash            bool
	Commit           bool
	CommitMessage    CommitMessageConfiguration
	PullRequest      PullRequestConfiguration
	// NoticeWriter receives LLM connection notices during the sync.
	NoticeWriter io.Writer
}

// NewSyncTask constructs the canonical sync task shared by the CLI and web API.
func NewSyncTask(name string, request SyncTaskOptions) workflow.TaskDefinition {
	parameters := map[string]any{
		taskOptionBranchRemote:          request.Remote,
		taskOptionRequireClean:          request.RequireClean,
		taskOptionWorktreeCommitMessage: worktreeAdoptionCommitMessageOptionsFromConfiguration(request.CommitMessage, request.NoticeWriter),
	}
	if request.Branch != "" {
		parameters[taskOptionBranchName] = request.Branch
	}
	if request.ConfiguredBranch != "" {
		parameters[taskOptionConfiguredDefaultBranch] = request.ConfiguredBranch
	}
	if request.Stash {
		parameters[taskOptionStashChanges] = true
	}
	if request.Commit {
		parameters[taskOptionCommitChanges] = true
	}
	if request.PullRequest.Title != "" {
		parameters[taskOptionPullRequestTitle] = request.PullRequest.Title
	}
	if request.PullRequest.Body != "" {
		parameters[taskOptionPullRequestBody] = request.PullRequest.Body
	}
	return workflow.TaskDefinition{
		Name:    name,
		Steps:   []workflow.TaskExecutionStep{workflow.TaskExecutionStepCustomActions},
		Actions: []workflow.TaskActionDefinition{{Type: taskTypeBranchSync, Options: parameters}},
	}
}
