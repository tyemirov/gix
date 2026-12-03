package workflow

import "io/fs"

const (
	optionTasksKeyConstant                   = "tasks"
	optionTaskNameKeyConstant                = "name"
	optionTaskEnsureCleanKeyConstant         = "ensure_clean"
	optionTaskEnsureCleanVariableKeyConstant = "ensure_clean_variable"
	optionTaskBranchKeyConstant              = "branch"
	optionTaskFilesKeyConstant               = "files"
	optionTaskCommitMessageKeyConstant       = "commit_message"
	optionTaskCommitKeyConstant              = "commit"
	optionTaskCommitNestedMessageKeyConstant = "message"
	optionTaskPullRequestKeyConstant         = "pull_request"
	optionTaskActionsKeyConstant             = "actions"
	optionTaskSafeguardsKeyConstant          = "safeguards"
	optionTaskStepsKeyConstant               = "steps"

	optionTaskBranchNameKeyConstant       = "name"
	optionTaskBranchStartPointKeyConstant = "start_point"
	optionTaskBranchPushRemoteKeyConstant = "push_remote"

	optionTaskFilePathKeyConstant         = "path"
	optionTaskFileContentKeyConstant      = "content"
	optionTaskFileModeKeyConstant         = "mode"
	optionTaskFilePermissionsKeyConstant  = "permissions"
	optionTaskFileReplacementsKeyConstant = "replacements"
	optionTaskReplacementFromKeyConstant  = "from"
	optionTaskReplacementToKeyConstant    = "to"

	optionTaskPRTitleKeyConstant       = "title"
	optionTaskPRBodyKeyConstant        = "body"
	optionTaskPRBaseKeyConstant        = "base"
	optionTaskPRDraftKeyConstant       = "draft"
	optionTaskActionTypeKeyConstant    = "type"
	optionTaskActionOptionsKeyConstant = "options"
)

const (
	defaultTaskFilePermissions = fs.FileMode(0o644)
	defaultTaskPushRemote      = "origin"
)

type taskFileExistsMode string

const (
	taskFileModeOverwrite       taskFileExistsMode = "overwrite"
	taskFileModeSkipIfExists    taskFileExistsMode = "skip-if-exists"
	taskFileModeAppendIfMissing taskFileExistsMode = "append-if-missing"
	taskFileModeReplace         taskFileExistsMode = "replace"
)

type taskExecutionStep string

const (
	taskExecutionStepBranchPrepare   taskExecutionStep = "branch.prepare"
	taskExecutionStepFilesApply      taskExecutionStep = "files.apply"
	taskExecutionStepGitStage        taskExecutionStep = "git.stage"
	taskExecutionStepGitCommit       taskExecutionStep = "git.commit"
	taskExecutionStepGitStageCommit  taskExecutionStep = "git.stage-commit"
	taskExecutionStepGitPush         taskExecutionStep = "git.push"
	taskExecutionStepPullRequest     taskExecutionStep = "pull-request.create"
	taskExecutionStepPullRequestOpen taskExecutionStep = "pull-request.open"
	taskExecutionStepCustomActions   taskExecutionStep = "actions"
)

// TaskExecutionStep describes the explicit steps a task should run.
type TaskExecutionStep = taskExecutionStep

const (
	// TaskExecutionStepBranchPrepare runs the branch creation workflow.
	TaskExecutionStepBranchPrepare TaskExecutionStep = taskExecutionStepBranchPrepare
	// TaskExecutionStepFilesApply writes templated files.
	TaskExecutionStepFilesApply TaskExecutionStep = taskExecutionStepFilesApply
	// TaskExecutionStepGitStage stages templated files without committing.
	TaskExecutionStepGitStage TaskExecutionStep = taskExecutionStepGitStage
	// TaskExecutionStepGitCommit commits staged changes.
	TaskExecutionStepGitCommit TaskExecutionStep = taskExecutionStepGitCommit
	// TaskExecutionStepGitStageCommit performs a combined stage + commit.
	TaskExecutionStepGitStageCommit TaskExecutionStep = taskExecutionStepGitStageCommit
	// TaskExecutionStepGitPush pushes the templated branch to the configured remote.
	TaskExecutionStepGitPush TaskExecutionStep = taskExecutionStepGitPush
	// TaskExecutionStepPullRequestCreate opens a draft/open PR without pushing.
	TaskExecutionStepPullRequestCreate TaskExecutionStep = taskExecutionStepPullRequest
	// TaskExecutionStepPullRequestOpen pushes and opens the PR in one step.
	TaskExecutionStepPullRequestOpen TaskExecutionStep = taskExecutionStepPullRequestOpen
	// TaskExecutionStepCustomActions runs imperative actions only.
	TaskExecutionStepCustomActions TaskExecutionStep = taskExecutionStepCustomActions
)

// TaskFileMode enumerates file handling semantics for task-managed files.
type TaskFileMode = taskFileExistsMode

const (
	// TaskFileModeOverwrite replaces existing files or creates new ones when absent.
	TaskFileModeOverwrite TaskFileMode = taskFileModeOverwrite
	// TaskFileModeSkipIfExists preserves existing files by skipping writes.
	TaskFileModeSkipIfExists TaskFileMode = taskFileModeSkipIfExists
	// TaskFileModeAppendIfMissing appends lines from the provided content only when they are missing, preserving existing entries.
	TaskFileModeAppendIfMissing TaskFileMode = taskFileModeAppendIfMissing
	// TaskFileModeReplace rewrites matching substrings inside existing files.
	TaskFileModeReplace TaskFileMode = taskFileModeReplace
)

// TaskDefinition describes a single repository task.
type TaskDefinition struct {
	Name                string
	EnsureClean         bool
	EnsureCleanVariable string
	Branch              TaskBranchDefinition
	Files               []TaskFileDefinition
	Actions             []TaskActionDefinition
	Commit              TaskCommitDefinition
	PullRequest         *TaskPullRequestDefinition
	Safeguards          map[string]any
	Steps               []taskExecutionStep
}

// TaskBranchDefinition describes branch behavior for a task.
type TaskBranchDefinition struct {
	NameTemplate       string
	StartPointTemplate string
	PushRemote         string
}

// TaskFileDefinition captures file mutation instructions.
type TaskFileDefinition struct {
	PathTemplate    string
	ContentTemplate string
	Mode            taskFileExistsMode
	ModeTemplate    string
	Permissions     fs.FileMode
	Replacements    []TaskReplacementDefinition
}

// TaskReplacementDefinition describes a text replacement operation.
type TaskReplacementDefinition struct {
	FromTemplate string
	ToTemplate   string
}

// TaskCommitDefinition describes commit metadata for a task.
type TaskCommitDefinition struct {
	MessageTemplate string
}

// TaskActionDefinition describes an imperative action executed as part of a task.
type TaskActionDefinition struct {
	Type    string
	Options map[string]any
}

// TaskPullRequestDefinition configures optional pull request creation.
type TaskPullRequestDefinition struct {
	TitleTemplate string
	BodyTemplate  string
	BaseTemplate  string
	Draft         bool
}

// TaskTemplateData exposes templating values for task rendering.
type TaskTemplateData struct {
	Task        TaskDefinition
	Repository  TaskRepositoryTemplateData
	Environment map[string]string
}

// TaskRepositoryTemplateData provides repository metadata for templating.
type TaskRepositoryTemplateData struct {
	Path                  string
	Owner                 string
	Name                  string
	FullName              string
	DefaultBranch         string
	PathDepth             int
	InitialClean          bool
	HasNestedRepositories bool
}
