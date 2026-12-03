package workflow

import (
	"context"
	"io"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/githubcli"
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
		{"named template scope", `{{define "identity"}}{{ .DefaultBranch }}{{end}}{{template "identity" .Repository}}`, true},
		{"conditional assignment", `{{ $data := .Task }}{{ if .Environment.use_repository }}{{ $data = .Repository }}{{ end }}{{ $data.Name }}`, true},
		{"complete data passed to a function", `{{ printf "%v" . }}`, true},
		{"whole root", "{{ . }}", true},
		{"whole root variable", "{{ $ }}", true},
		{"root variable", "{{ $.Repository.DefaultBranch }}", true},
		{"literal documentation", "The field .Repository.DefaultBranch identifies the default branch.", false},
		{"literal after local template", "{{ .Environment.name }} documents .Repository.DefaultBranch.", false},
		{"quoted template string", "{{ \".Repository.DefaultBranch\" }}", false},
		{"template comment", "{{/* .Repository.DefaultBranch */}}Local file", false},
		{"local repository path", `{{ $.Repository.Path }}`, false},
		{"local repository alias", `{{ $repo := .Repository }}{{ $repo.PathDepth }}`, false},
		{"local repository scope", `{{ with .Repository }}{{ .Path }}{{ end }}`, false},
		{"local root alias", `{{ $data := . }}{{ $data.Task.Name }}`, false},
		{"local named template scope", `{{define "path"}}{{ .Path }}{{end}}{{template "path" .Repository}}`, false},
		{"unreached named template", `{{define "identity"}}{{ .Repository.FullName }}{{end}}{{ .Task.Name }}`, false},
		{"local range scope", `{{ range .Environment }}{{ . }}{{ end }}`, false},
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

func TestExecutorRendersStandaloneOperationsWithRepositoryMetadata(t *testing.T) {
	for _, scenario := range []struct {
		name          string
		build         func(map[string]any) (Operation, error)
		options       map[string]any
		wantArguments []string
		wantDirectory string
		wantGit       [][]string
	}{
		{
			name: "command arguments", build: buildCommandRunOperation,
			options:       map[string]any{"command": []string{"echo", `{{define "identity"}}{{(.Repository).FullName}}{{end}}{{template "identity" $}}`}},
			wantArguments: []string{"canonical/project"},
		},
		{
			name: "scalar command arguments", build: buildCommandRunOperation,
			options:       map[string]any{"command": `echo {{.Repository.Name}}`},
			wantArguments: []string{"project"},
		},
		{
			name: "command working directory", build: buildCommandRunOperation,
			options:       map[string]any{"command": "echo example", "working_directory": `modules/{{- with .Repository -}}{{ .Name }}{{- end -}}`},
			wantArguments: []string{"example"}, wantDirectory: filepath.Join("modules", "project"),
		},
		{
			name: "git stage paths", build: buildGitStageOperation,
			options: map[string]any{"paths": []string{`docs/{{ $.Repository.Name }}.md`}},
			wantGit: [][]string{{"add", "--", "docs/project.md"}},
		},
		{
			name: "git commit message", build: buildGitCommitOperation,
			options: map[string]any{"commit_message": `Update {{ $data := . }}{{ $data.Repository.FullName }}`},
			wantGit: [][]string{{"commit", "-m", "Update canonical/project"}},
		},
		{
			name: "git stage commit paths", build: buildGitStageCommitOperation,
			options: map[string]any{"paths": []string{`{{ .Repository.Name | printf "%s.md" }}`}, "commit_message": "Update docs"},
			wantGit: [][]string{{"add", "--", "project.md"}, {"commit", "-m", "Update docs"}},
		},
		{
			name: "git stage commit message", build: buildGitStageCommitOperation,
			options: map[string]any{"paths": []string{"docs.md"}, "commit_message": `Update {{ .Repository.DefaultBranch }}`},
			wantGit: [][]string{{"add", "--", "docs.md"}, {"commit", "-m", "Update trunk"}},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root := t.TempDir()
			operation, err := scenario.build(scenario.options)
			require.NoError(t, err)
			gitExecutor := &workflowTemplateTestExecutor{stubWorkflowGitExecutor: newStubWorkflowGitExecutor()}
			resolver := &stubGitHubMetadataResolver{metadata: githubcli.RepositoryMetadata{NameWithOwner: "canonical/project", DefaultBranch: "trunk"}}
			executor := NewExecutor([]Operation{operation}, Dependencies{
				RepositoryDiscoverer: executorStubRepositoryDiscoverer{repositories: []string{root}},
				GitExecutor:          gitExecutor, RepositoryManager: &stubGitRepositoryManager{remoteURL: "https://github.com/old/alias.git"},
				GitHubMetadataResolver: resolver, Output: io.Discard, Errors: io.Discard,
			})
			outcome, err := executor.Execute(context.Background(), []string{root}, RuntimeOptions{})
			require.NoError(t, err)
			require.Equal(t, 1, outcome.RepositoryCount)
			if scenario.wantArguments != nil {
				require.Equal(t, []execshell.ShellCommand{{Name: "echo", Details: execshell.CommandDetails{
					Arguments: scenario.wantArguments, WorkingDirectory: filepath.Join(root, scenario.wantDirectory),
				}}}, gitExecutor.shellCommands)
			}
			require.Equal(t, scenario.wantGit, gitExecutor.mutations)
		})
	}
}

func TestExecutorRendersLocalStandaloneTemplateWithoutForgeResolver(t *testing.T) {
	root := t.TempDir()
	operation, err := buildCommandRunOperation(map[string]any{
		"command":           []string{"echo", `{{with .Environment.input}}{{ . }}{{end}}`, `{{ .Task.Name }}`},
		"working_directory": `{{ $.Repository.Path }}`,
	})
	require.NoError(t, err)
	gitExecutor := &workflowTemplateTestExecutor{stubWorkflowGitExecutor: newStubWorkflowGitExecutor()}
	executor := NewExecutor([]Operation{operation}, Dependencies{
		RepositoryDiscoverer: executorStubRepositoryDiscoverer{repositories: []string{root}},
		GitExecutor:          gitExecutor, RepositoryManager: &stubGitRepositoryManager{},
		Output: io.Discard, Errors: io.Discard,
	})
	_, err = executor.Execute(context.Background(), []string{root}, RuntimeOptions{Variables: map[string]string{"input": "local argument"}})
	require.NoError(t, err)
	require.Equal(t, []execshell.ShellCommand{{Name: "echo", Details: execshell.CommandDetails{
		Arguments: []string{"local argument", commandRunTaskNameConstant}, WorkingDirectory: root,
	}}}, gitExecutor.shellCommands)
}

func TestExecutorPreservesAuditExclusionForExplicitWorktreeRoot(t *testing.T) {
	root := t.TempDir()
	operation, err := buildGitCommitOperation(map[string]any{"commit_message": `Update {{ .Repository.Name }}`})
	require.NoError(t, err)
	gitExecutor := &workflowTemplateTestExecutor{stubWorkflowGitExecutor: newStubWorkflowGitExecutor()}
	executor := NewExecutor([]Operation{operation}, Dependencies{
		RepositoryDiscoverer: executorStubRepositoryDiscoverer{repositories: []string{root}},
		GitExecutor:          gitExecutor, RepositoryManager: &stubGitRepositoryManager{remoteURL: "https://gitlab.com/owner/project.git"},
		GitHubMetadataResolver: &stubGitHubMetadataResolver{}, Output: io.Discard, Errors: io.Discard,
	})
	outcome, err := executor.Execute(context.Background(), []string{root}, RuntimeOptions{})
	require.NoError(t, err)
	require.Equal(t, 0, outcome.RepositoryCount)
	require.Empty(t, gitExecutor.mutations)
}

type workflowTemplateTestExecutor struct {
	*stubWorkflowGitExecutor
	shellCommands []execshell.ShellCommand
	mutations     [][]string
}

func (executor *workflowTemplateTestExecutor) ExecuteGit(ctx context.Context, details execshell.CommandDetails) (execshell.ExecutionResult, error) {
	switch firstArgument(details.Arguments) {
	case "add", "commit":
		executor.mutations = append(executor.mutations, details.Arguments)
		return execshell.ExecutionResult{}, nil
	default:
		return executor.stubWorkflowGitExecutor.ExecuteGit(ctx, details)
	}
}

func (executor *workflowTemplateTestExecutor) Execute(_ context.Context, command execshell.ShellCommand) (execshell.ExecutionResult, error) {
	executor.shellCommands = append(executor.shellCommands, command)
	return execshell.ExecutionResult{}, nil
}
