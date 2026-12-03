package workflow

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTaskMetadataRequirementsFollowExecutedActions(t *testing.T) {
	localBranch := TaskBranchDefinition{NameTemplate: "automation-docs", StartPointTemplate: "main"}
	literalFile := []TaskFileDefinition{{PathTemplate: "docs/POLICY.md", ContentTemplate: "policy"}}
	cases := []struct {
		name             string
		task             TaskDefinition
		requiresMetadata bool
	}{
		{
			name: "files add with local branch and push disabled",
			task: TaskDefinition{Branch: localBranch, Files: literalFile, Commit: TaskCommitDefinition{MessageTemplate: "docs: add policy"}, Steps: []TaskExecutionStep{TaskExecutionStepBranchPrepare, TaskExecutionStepFilesApply, TaskExecutionStepGitStageCommit}},
		},
		{
			name: "local branch and default Git pipeline",
			task: TaskDefinition{Branch: localBranch, Files: literalFile},
		},
		{
			name: "unused branch settings",
			task: TaskDefinition{Branch: TaskBranchDefinition{NameTemplate: "{{ .Repository.Name }}"}, Files: literalFile, Steps: []TaskExecutionStep{TaskExecutionStepFilesApply}},
		},
		{
			name: "unused pull request declaration",
			task: TaskDefinition{Files: literalFile, PullRequest: &TaskPullRequestDefinition{TitleTemplate: "Review", BodyTemplate: "Changes"}, Steps: []TaskExecutionStep{TaskExecutionStepFilesApply}},
		},
		{
			name: "unused custom action",
			task: TaskDefinition{Files: literalFile, Actions: []TaskActionDefinition{{Type: "branch.sync"}}, Steps: []TaskExecutionStep{TaskExecutionStepFilesApply}},
		},
		{
			name:             "branch preparation uses remote default",
			task:             TaskDefinition{Branch: TaskBranchDefinition{NameTemplate: "automation-docs"}, Files: literalFile, Steps: []TaskExecutionStep{TaskExecutionStepBranchPrepare, TaskExecutionStepFilesApply}},
			requiresMetadata: true,
		},
		{
			name:             "default pipeline uses remote default",
			task:             TaskDefinition{Files: literalFile},
			requiresMetadata: true,
		},
		{
			name:             "branch name uses repository metadata",
			task:             TaskDefinition{Branch: TaskBranchDefinition{NameTemplate: "{{ .Repository.Name }}", StartPointTemplate: "main"}, Files: literalFile, Steps: []TaskExecutionStep{TaskExecutionStepBranchPrepare}},
			requiresMetadata: true,
		},
		{
			name:             "file content uses repository metadata",
			task:             TaskDefinition{Files: []TaskFileDefinition{{PathTemplate: "README.md", ContentTemplate: "{{ .Repository.FullName }}"}}, Steps: []TaskExecutionStep{TaskExecutionStepFilesApply}},
			requiresMetadata: true,
		},
		{
			name:             "commit uses repository metadata",
			task:             TaskDefinition{Commit: TaskCommitDefinition{MessageTemplate: "docs: update {{ .Repository.Name }}"}, Steps: []TaskExecutionStep{TaskExecutionStepGitCommit}},
			requiresMetadata: true,
		},
		{
			name:             "pull request execution",
			task:             TaskDefinition{Branch: localBranch, PullRequest: &TaskPullRequestDefinition{TitleTemplate: "Review", BodyTemplate: "Changes", BaseTemplate: "main"}, Steps: []TaskExecutionStep{TaskExecutionStepPullRequestCreate}},
			requiresMetadata: true,
		},
		{
			name:             "custom forge action execution",
			task:             TaskDefinition{Actions: []TaskActionDefinition{{Type: "branch.switch"}}, Steps: []TaskExecutionStep{TaskExecutionStepCustomActions}},
			requiresMetadata: true,
		},
		{
			name: "native sync resolves its own remote metadata",
			task: TaskDefinition{Actions: []TaskActionDefinition{{Type: "branch.sync"}}, Steps: []TaskExecutionStep{TaskExecutionStepCustomActions}},
		},
		{
			name:             "native sync option uses preloaded repository metadata",
			task:             TaskDefinition{Actions: []TaskActionDefinition{{Type: "branch.sync", Options: map[string]any{"branch": "{{ .Repository.DefaultBranch }}"}}}, Steps: []TaskExecutionStep{TaskExecutionStepCustomActions}},
			requiresMetadata: true,
		},
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			operation := &TaskOperation{tasks: []TaskDefinition{scenario.task}}
			nodes := []*OperationNode{{Operation: operation}}
			require.Equal(t, scenario.requiresMetadata, RequiresRepositoryMetadata(nodes))
		})
	}
}

func TestRepositoryMetadataReferencesInsideTemplateActions(t *testing.T) {
	cases := []struct {
		name             string
		content          string
		requiresMetadata bool
	}{
		{"field access", "{{ .Repository.DefaultBranch }}", true},
		{"with scope", "{{ with .Repository }}{{ .DefaultBranch }}{{ end }}", true},
		{"variable assignment", "{{ $repo := .Repository }}{{ $repo.FullName }}", true},
		{"root alias", "{{ $data := . }}{{ $data.Repository.DefaultBranch }}", true},
		{"whole root", "{{ . }}", true},
		{"whole root variable", "{{ $ }}", true},
		{"root variable", "{{ $.Repository.DefaultBranch }}", true},
		{"literal documentation", "The field .Repository.DefaultBranch identifies the default branch.", false},
		{"literal after local template", "{{ .Environment.name }} documents .Repository.DefaultBranch.", false},
		{"quoted template string", "{{ \".Repository.DefaultBranch\" }}", false},
		{"template comment", "{{/* .Repository.DefaultBranch */}}Local file", false},
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			task := TaskDefinition{
				Files: []TaskFileDefinition{{PathTemplate: "README.md", ContentTemplate: scenario.content}},
				Steps: []TaskExecutionStep{TaskExecutionStepFilesApply},
			}
			nodes := []*OperationNode{{Operation: &TaskOperation{tasks: []TaskDefinition{task}}}}
			require.Equal(t, scenario.requiresMetadata, RequiresRepositoryMetadata(nodes))
		})
	}
}
