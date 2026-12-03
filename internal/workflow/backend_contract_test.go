package workflow

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tyemirov/gix/internal/audit"
	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/gitrepo"
	"github.com/tyemirov/gix/internal/repos/filesystem"
)

func TestRepositoryHardStopSurvivesGlobalReport(t *testing.T) {
	repository := NewRepositoryState(audit.RepositoryInspection{Path: "/repositories/example"})
	executed := false
	guard := &stubRepositoryOperation{name: "guard", executeFunc: func(context.Context, *Environment, *RepositoryState) error {
		return errRepositorySkipped
	}}
	mutation := &stubRepositoryOperation{name: "mutate", executeFunc: func(context.Context, *Environment, *RepositoryState) error {
		executed = true
		return nil
	}}
	stages := []OperationStage{
		{Operations: []*OperationNode{{Name: "guard", Operation: guard}}},
		{Operations: []*OperationNode{{Name: "report", Operation: &stubGlobalOperation{name: "report"}}}},
		{Operations: []*OperationNode{{Name: "mutate", Operation: mutation}}},
	}
	runOperationStages(context.Background(), stages, &Environment{}, &State{Repositories: []*RepositoryState{repository}}, nil, 1)
	require.False(t, executed, "a report must preserve a repository hard stop")
}

func TestRepositoryCaptureSurvivesGlobalReport(t *testing.T) {
	repository := NewRepositoryState(audit.RepositoryInspection{Path: "/repositories/example"})
	capture := &stubRepositoryOperation{name: "capture", executeFunc: func(_ context.Context, environment *Environment, _ *RepositoryState) error {
		environment.Variables.Set(VariableName("message"), "captured text")
		return nil
	}}
	var captured string
	consume := &stubRepositoryOperation{name: "consume", executeFunc: func(_ context.Context, environment *Environment, _ *RepositoryState) error {
		captured, _ = environment.Variables.Get(VariableName("message"))
		return nil
	}}
	stages := []OperationStage{
		{Operations: []*OperationNode{{Name: "capture", Operation: capture}}},
		{Operations: []*OperationNode{{Name: "report", Operation: &stubGlobalOperation{name: "report"}}}},
		{Operations: []*OperationNode{{Name: "consume", Operation: consume}}},
	}
	environment := &Environment{Variables: NewVariableStore()}
	runOperationStages(context.Background(), stages, environment, &State{Repositories: []*RepositoryState{repository}}, nil, 1)
	require.Equal(t, "captured text", captured)
}

func TestRepositoryCapturesRemainIsolatedAcrossGlobalReport(t *testing.T) {
	repositories := []*RepositoryState{{Path: "/repositories/first"}, {Path: "/repositories/second"}}
	capture := &stubRepositoryOperation{name: "capture", executeFunc: func(_ context.Context, environment *Environment, repository *RepositoryState) error {
		environment.Variables.Set(VariableName("message"), repository.Path)
		return nil
	}}
	consume := &stubRepositoryOperation{name: "consume", executeFunc: func(_ context.Context, environment *Environment, repository *RepositoryState) error {
		value, exists := environment.Variables.Get(VariableName("message"))
		if !exists || value != repository.Path {
			return errors.New("repository capture was lost or leaked")
		}
		return nil
	}}
	stages := []OperationStage{
		{Operations: []*OperationNode{{Name: "capture", Operation: capture}}},
		{Operations: []*OperationNode{{Name: "report", Operation: &stubGlobalOperation{name: "report"}}}},
		{Operations: []*OperationNode{{Name: "consume", Operation: consume}}},
	}
	result := runOperationStages(context.Background(), stages, &Environment{Variables: NewVariableStore()}, &State{Repositories: repositories}, nil, 2)
	require.Empty(t, result.failures)
}

func TestMixedScopeStageHonorsRepositoryHardStop(t *testing.T) {
	repository := &RepositoryState{Path: "/repository"}
	executed := false
	guard := &stubRepositoryOperation{name: "guard", executeFunc: func(context.Context, *Environment, *RepositoryState) error { return errRepositorySkipped }}
	mutation := &stubRepositoryOperation{name: "mutation", executeFunc: func(context.Context, *Environment, *RepositoryState) error { executed = true; return nil }}
	stages := []OperationStage{
		{Operations: []*OperationNode{{Name: "guard", Operation: guard}}},
		{Operations: []*OperationNode{
			{Name: "report", Operation: &stubGlobalOperation{name: "report"}},
			{Name: "mutation", Operation: mutation},
		}},
	}
	runOperationStages(context.Background(), stages, &Environment{}, &State{Repositories: []*RepositoryState{repository}}, nil, 1)
	require.False(t, executed)
}

func TestTaskConfigurationRejectsMalformedSafeguards(t *testing.T) {
	cases := []struct {
		name  string
		guard map[string]any
	}{
		{"flat", map[string]any{"branch": "main"}},
		{"block type", map[string]any{"hard_stop": true}},
		{"branch list type", map[string]any{"hard_stop": map[string]any{"branch_in": 123}}},
		{"path list element", map[string]any{"hard_stop": map[string]any{"paths": []any{false}}}},
		{"unknown directive", map[string]any{"hard_stop": map[string]any{"require_celan": true}}},
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			_, err := buildTaskDefinition(map[string]any{
				"name":       "guarded task",
				"files":      []any{map[string]any{"path": "README.md", "content": "updated"}},
				"safeguards": scenario.guard,
			})
			require.Error(t, err)
		})
	}
}

func TestRequireChangesStillChecksBranchAndPaths(t *testing.T) {
	manager, err := gitrepo.NewRepositoryManager(&recordingGitExecutor{currentBranch: "feature", worktreeClean: true})
	require.NoError(t, err)
	repository := &RepositoryState{Path: "/repositories/example"}
	environment := &Environment{RepositoryManager: manager, FileSystem: newFakeFileSystem(nil)}
	environment.RecordMutatedFile(repository, "changed.txt")
	for _, guard := range []map[string]any{
		{"require_changes": true, "branch": "main"},
		{"require_changes": true, "paths": []string{"missing.txt"}},
	} {
		pass, _, err := EvaluateSafeguards(context.Background(), environment, repository, guard)
		require.NoError(t, err)
		require.False(t, pass)
	}
}

func TestTaskPlannerRejectsParentRelativeWrite(t *testing.T) {
	repository := &RepositoryState{Path: "/repositories/example"}
	task := TaskDefinition{Name: "write file", Files: []TaskFileDefinition{{PathTemplate: "../sibling/important.txt", Mode: TaskFileModeOverwrite}}}
	_, err := newTaskPlanner(task, buildTaskTemplateData(repository, task, nil)).BuildPlan(&Environment{FileSystem: newFakeFileSystem(nil)}, repository)
	require.Error(t, err)
}

func TestTaskPlannerRendersConfiguredLicenseFileMode(t *testing.T) {
	for _, mode := range []string{"skip-if-exists", "append-if-missing"} {
		t.Run(mode, func(t *testing.T) {
			task, err := buildTaskDefinition(map[string]any{
				"name": "license",
				"files": []any{map[string]any{
					"path": "LICENSE", "content": "new license",
					"mode": "{{ .Environment.license_mode }}",
				}},
			})
			require.NoError(t, err)
			repository := &RepositoryState{Path: "/repositories/example"}
			environment := &Environment{FileSystem: newFakeFileSystem(map[string][]byte{filepath.Join(repository.Path, "LICENSE"): []byte("existing license")})}
			plan, err := newTaskPlanner(task, buildTaskTemplateData(repository, task, map[string]string{"license_mode": mode})).BuildPlan(environment, repository)
			require.NoError(t, err)
			require.Equal(t, mode, string(plan.fileChanges[0].mode))
			if mode == "skip-if-exists" {
				require.False(t, plan.fileChanges[0].apply)
			}
		})
	}
}

func TestTaskConfigurationRejectsUnknownExplicitFileMode(t *testing.T) {
	_, err := buildTaskDefinition(map[string]any{
		"name":  "license",
		"files": []any{map[string]any{"path": "LICENSE", "mode": "skip-if-exist"}},
	})
	require.Error(t, err)
}

func TestTaskCommitUsesDocumentedMessage(t *testing.T) {
	task, err := buildTaskDefinition(map[string]any{
		"name":   "license",
		"files":  []any{map[string]any{"path": "LICENSE"}},
		"commit": map[string]any{"message": "chore: update license"},
	})
	require.NoError(t, err)
	require.Equal(t, "chore: update license", task.Commit.MessageTemplate)
}

func TestTaskRestorationFailureIsReturned(t *testing.T) {
	restoreFailure := errors.New("outside checkout prevents restoration")
	gitExecutor := &restorationFailureExecutor{failure: restoreFailure}
	manager, err := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, err)
	executor := taskExecutor{
		environment: &Environment{GitExecutor: gitExecutor, RepositoryManager: manager},
		repository:  &RepositoryState{Path: "/repositories/example"},
		plan: taskPlan{
			fileChanges:   []taskFileChange{{apply: true}},
			workflowSteps: []workflowAction{restoreTestAction{}},
		},
	}
	err = executor.Execute(context.Background())
	require.ErrorIs(t, err, restoreFailure)
}

type restorationFailureExecutor struct {
	recordingGitExecutor
	failure         error
	cleanupCanceled bool
	cleanupCalled   bool
}

func (executor *restorationFailureExecutor) ExecuteGit(ctx context.Context, details execshell.CommandDetails) (execshell.ExecutionResult, error) {
	if len(details.Arguments) > 0 && details.Arguments[0] == "checkout" {
		executor.cleanupCalled = true
		executor.cleanupCanceled = ctx.Err() != nil
		return execshell.ExecutionResult{}, executor.failure
	}
	return execshell.ExecutionResult{StandardOutput: "main\n"}, nil
}

type restoreTestAction struct{ cancel context.CancelFunc }

func (restoreTestAction) Name() string          { return "test" }
func (restoreTestAction) Guards() []actionGuard { return nil }
func (action restoreTestAction) Execute(_ context.Context, execution *ExecutionContext) error {
	execution.markBranchPrepared()
	if action.cancel != nil {
		action.cancel()
		return context.Canceled
	}
	return errors.New("task failed")
}

func TestTaskRestorationSurvivesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gitExecutor := &restorationFailureExecutor{}
	manager, err := gitrepo.NewRepositoryManager(gitExecutor)
	require.NoError(t, err)
	executor := taskExecutor{
		environment: &Environment{GitExecutor: gitExecutor, RepositoryManager: manager},
		repository:  &RepositoryState{Path: "/repository"},
		plan:        taskPlan{fileChanges: []taskFileChange{{apply: true}}, workflowSteps: []workflowAction{restoreTestAction{cancel: cancel}}},
	}
	err = executor.Execute(ctx)
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, gitExecutor.cleanupCalled)
	require.False(t, gitExecutor.cleanupCanceled)
}

func TestTaskPlannerRejectsSymbolicLinkOutsideRepository(t *testing.T) {
	fixture := t.TempDir()
	repositoryPath := filepath.Join(fixture, "repository")
	otherPath := filepath.Join(fixture, "other")
	require.NoError(t, os.MkdirAll(repositoryPath, 0o755))
	require.NoError(t, os.MkdirAll(otherPath, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(otherPath, "sentinel.txt"), []byte("preserve"), 0o644))
	require.NoError(t, os.Symlink(otherPath, filepath.Join(repositoryPath, "linked")))
	repository := &RepositoryState{Path: repositoryPath}
	task := TaskDefinition{Name: "write", Files: []TaskFileDefinition{{PathTemplate: "linked/sentinel.txt", Mode: TaskFileModeOverwrite, ContentTemplate: "changed"}}}
	_, err := newTaskPlanner(task, buildTaskTemplateData(repository, task, nil)).BuildPlan(&Environment{FileSystem: filesystem.OSFileSystem{}}, repository)
	require.Error(t, err)
	content, err := os.ReadFile(filepath.Join(otherPath, "sentinel.txt"))
	require.NoError(t, err)
	require.Equal(t, "preserve", string(content))
}

func TestTaskFileApplyRejectsAliasChangedAfterPlanning(t *testing.T) {
	fixture := t.TempDir()
	repositoryPath := filepath.Join(fixture, "repository")
	otherPath := filepath.Join(fixture, "other")
	require.NoError(t, os.MkdirAll(filepath.Join(repositoryPath, "nested"), 0o755))
	require.NoError(t, os.MkdirAll(otherPath, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(otherPath, "file.txt"), []byte("preserve"), 0o644))
	repository := &RepositoryState{Path: repositoryPath}
	task := TaskDefinition{Name: "write", Files: []TaskFileDefinition{{PathTemplate: "nested/file.txt", Mode: TaskFileModeOverwrite, ContentTemplate: "changed"}}}
	environment := &Environment{FileSystem: filesystem.OSFileSystem{}}
	plan, err := newTaskPlanner(task, buildTaskTemplateData(repository, task, nil)).BuildPlan(environment, repository)
	require.NoError(t, err)
	require.NoError(t, os.Rename(filepath.Join(repositoryPath, "nested"), filepath.Join(repositoryPath, "original")))
	require.NoError(t, os.Symlink(otherPath, filepath.Join(repositoryPath, "nested")))
	err = (filesApplyAction{changes: plan.fileChanges}).Execute(context.Background(), &ExecutionContext{Environment: environment, Repository: repository})
	require.Error(t, err)
	content, err := os.ReadFile(filepath.Join(otherPath, "file.txt"))
	require.NoError(t, err)
	require.Equal(t, "preserve", string(content))
}

func TestWorkflowRejectsRetiredCommandAliases(t *testing.T) {
	for _, command := range [][]string{{"repo", "tasks", "apply"}, {"repo", "folder", "rename"}, {"branch-default"}, {"branch", "default"}} {
		_, err := BuildOperations(Configuration{Steps: []StepConfiguration{{Command: command}}})
		require.Error(t, err)
	}
}

func TestWorkflowStagesOnlySelectedLiteralFile(t *testing.T) {
	root := t.TempDir()
	gitExecutor, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
	require.NoError(t, err)
	_, err = gitExecutor.ExecuteGit(context.Background(), execshell.CommandDetails{WorkingDirectory: root, Arguments: []string{"init"}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "report[2026].txt"), []byte("selected"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "report2.txt"), []byte("unselected"), 0o644))
	action := gitStageAction{changes: []taskFileChange{{relativePath: "report[2026].txt", apply: true}}}
	err = action.Execute(context.Background(), &ExecutionContext{Environment: &Environment{GitExecutor: gitExecutor}, Repository: &RepositoryState{Path: root}})
	require.NoError(t, err)
	result, err := gitExecutor.ExecuteGit(context.Background(), execshell.CommandDetails{WorkingDirectory: root, Arguments: []string{"diff", "--cached", "--name-only", "-z"}})
	require.NoError(t, err)
	require.Equal(t, "report[2026].txt\x00", result.StandardOutput)
}

func TestReplacementQuestionMarkMatchesOnePathCharacter(t *testing.T) {
	root := newFakeFileSystem(map[string][]byte{
		"/repository/foo/bar.txt": []byte("original"),
		"/repository/foo-bar.txt": []byte("original"),
	})
	repository := &RepositoryState{Path: "/repository"}
	task := TaskDefinition{Name: "replace", Files: []TaskFileDefinition{{
		PathTemplate: "**/foo?bar.txt", Mode: TaskFileModeReplace,
		Replacements: []TaskReplacementDefinition{{FromTemplate: "original", ToTemplate: "updated"}},
	}}}
	plan, err := newTaskPlanner(task, buildTaskTemplateData(repository, task, nil)).BuildPlan(&Environment{FileSystem: root}, repository)
	require.NoError(t, err)
	require.Len(t, plan.fileChanges, 1)
	require.Equal(t, "foo-bar.txt", plan.fileChanges[0].relativePath)
}

func TestLocalFileWorkflowAvoidsForgeInspection(t *testing.T) {
	root := t.TempDir()
	manager := &unavailableRemoteManager{}
	operation, err := buildTaskOperation(map[string]any{"tasks": []any{map[string]any{
		"name": "write", "ensure_clean": false,
		"steps": []string{"files.apply"},
		"files": []any{map[string]any{"path": "README.md", "content": "local data"}},
	}}})
	require.NoError(t, err)
	executor := NewExecutor([]Operation{operation}, Dependencies{
		RepositoryDiscoverer: &stubRepositoryDiscoverer{repositories: []string{root}},
		GitExecutor:          &stubGitExecutor{}, RepositoryManager: manager,
		FileSystem: filesystem.OSFileSystem{}, Output: io.Discard, Errors: io.Discard,
	})
	_, err = executor.Execute(context.Background(), []string{root}, RuntimeOptions{SkipRepositoryMetadata: true})
	require.NoError(t, err)
	content, err := os.ReadFile(filepath.Join(root, "README.md"))
	require.NoError(t, err)
	require.Equal(t, "local data", string(content))
	require.Zero(t, manager.remoteCalls)
}

type unavailableRemoteManager struct {
	stubGitRepositoryManager
	remoteCalls int
}

func (manager *unavailableRemoteManager) GetRemoteURL(context.Context, string, string) (string, error) {
	manager.remoteCalls++
	return "", errors.New("remote inspection is unavailable")
}
