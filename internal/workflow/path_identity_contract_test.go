package workflow

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/gitrepo"
	"github.com/tyemirov/gix/internal/repos/discovery"
	repoerrors "github.com/tyemirov/gix/internal/repos/errors"
	"github.com/tyemirov/gix/internal/repos/filesystem"
	"github.com/tyemirov/gix/internal/repos/shared"
)

type pathIdentityEventRecorder struct {
	mutex  sync.Mutex
	events []shared.Event
}

func (recorder *pathIdentityEventRecorder) HandleEvent(event shared.Event, _ io.Writer) {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	recorder.events = append(recorder.events, event)
}

func TestWorkflowPreservesWhitespaceFileSelection(t *testing.T) {
	for _, testCase := range []struct {
		name         string
		pathTemplate string
		selectedPath string
	}{
		{name: "literal_terminal_space", pathTemplate: "notes ", selectedPath: "notes "},
		{name: "literal_leading_space", pathTemplate: " notes", selectedPath: " notes"},
		{name: "template_terminal_text", pathTemplate: `{{ "notes" }} `, selectedPath: "notes "},
		{name: "template_rendered_value", pathTemplate: `{{ "notes " }}`, selectedPath: "notes "},
		{name: "whitespace_name", pathTemplate: " ", selectedPath: " "},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			root := t.TempDir()
			output, err := exec.Command("git", "init", "--initial-branch=main", root).CombinedOutput()
			require.NoError(t, err, string(output))
			for _, path := range []string{"notes", testCase.selectedPath} {
				file, err := os.Create(filepath.Join(root, path))
				require.NoError(t, err)
				_, err = io.WriteString(file, "original")
				require.NoError(t, err)
				require.NoError(t, file.Close())
			}
			gitExecutor, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
			require.NoError(t, err)
			manager, err := gitrepo.NewRepositoryManager(gitExecutor)
			require.NoError(t, err)
			operation, err := buildTaskOperation(map[string]any{"tasks": []any{map[string]any{
				"name": "write and stage exact file", "ensure_clean": false,
				"steps": []string{"files.apply", "git.stage"},
				"files": []any{map[string]any{"path": testCase.pathTemplate, "content": "selected"}},
			}}})
			require.NoError(t, err)
			executor := NewExecutor([]Operation{operation}, Dependencies{
				RepositoryDiscoverer: discovery.NewFilesystemRepositoryDiscoverer(),
				GitExecutor:          gitExecutor, RepositoryManager: manager,
				FileSystem: filesystem.OSFileSystem{}, Output: io.Discard, Errors: io.Discard,
				DisableWorkflowLogging: true,
			})
			_, err = executor.Execute(context.Background(), []string{root}, RuntimeOptions{})
			require.NoError(t, err)
			unselectedContent, err := os.ReadFile(filepath.Join(root, "notes"))
			require.NoError(t, err)
			require.Equal(t, "original", string(unselectedContent), "unselected adjacent file must remain unchanged")
			selectedContent, err := os.ReadFile(filepath.Join(root, testCase.selectedPath))
			require.NoError(t, err)
			require.Equal(t, "selected", string(selectedContent))
			result, err := gitExecutor.ExecuteGit(context.Background(), execshell.CommandDetails{
				WorkingDirectory: root, Arguments: []string{"diff", "--cached", "--name-only", "-z"},
			})
			require.NoError(t, err)
			require.Equal(t, testCase.selectedPath+"\x00", result.StandardOutput)
		})
	}
}

func TestWorkflowPreservesWhitespaceRepositorySelection(t *testing.T) {
	for _, selectBoth := range []bool{false, true} {
		name := "selected_terminal_space_only"
		if selectBoth {
			name = "distinct_terminal_space_repositories"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			unspaced := filepath.Join(root, "repository")
			spaced := filepath.Join(root, "repository ")
			for _, repository := range []string{unspaced, spaced} {
				output, err := exec.Command("git", "init", "--initial-branch=main", repository).CombinedOutput()
				require.NoError(t, err, string(output))
			}
			require.NotEqual(t, canonicalRepositoryIdentifier(unspaced), canonicalRepositoryIdentifier(spaced))

			gitExecutor, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
			require.NoError(t, err)
			manager, err := gitrepo.NewRepositoryManager(gitExecutor)
			require.NoError(t, err)
			operation, err := buildTaskOperation(map[string]any{"tasks": []any{map[string]any{
				"name": "write and stage selected marker", "ensure_clean": false,
				"steps": []string{"files.apply", "git.stage"},
				"files": []any{map[string]any{"path": "marker.txt", "content": "selected"}},
			}}})
			require.NoError(t, err)
			recorder := &pathIdentityEventRecorder{}
			executor := NewExecutor([]Operation{operation}, Dependencies{
				RepositoryDiscoverer: discovery.NewFilesystemRepositoryDiscoverer(),
				GitExecutor:          gitExecutor, RepositoryManager: manager,
				FileSystem: filesystem.OSFileSystem{}, Output: io.Discard, Errors: io.Discard,
				DisableWorkflowLogging: true,
				ReporterOptions:        []shared.ReporterOption{shared.WithEventFormatter(recorder)},
			})
			roots := []string{spaced}
			expectedCount := 1
			if selectBoth {
				roots = []string{unspaced, spaced}
				expectedCount = 2
			}
			outcome, err := executor.Execute(context.Background(), roots, RuntimeOptions{})
			require.NoError(t, err)
			require.Equal(t, expectedCount, outcome.RepositoryCount)
			require.Equal(t, expectedCount, outcome.ReporterSummaryData.TotalRepositories)
			require.Len(t, outcome.OperationOutcomes, expectedCount)
			operationNames := make([]string, 0, len(outcome.OperationOutcomes))
			for _, operationOutcome := range outcome.OperationOutcomes {
				operationNames = append(operationNames, operationOutcome.Name)
			}
			expectedNames := []string{spaced + ":" + executor.nodes[0].Name}
			if selectBoth {
				expectedNames = append(expectedNames, unspaced+":"+executor.nodes[0].Name)
			}
			require.ElementsMatch(t, expectedNames, operationNames)
			operationIdentities := map[string]string{}
			for _, event := range recorder.events {
				if event.Code == shared.EventCodeWorkflowStepSummary {
					operationIdentities[event.RepositoryPath] = event.RepositoryIdentifier
				}
			}
			expectedIdentities := map[string]string{spaced: spaced}
			if selectBoth {
				expectedIdentities[unspaced] = unspaced
			}
			require.Equal(t, expectedIdentities, operationIdentities)
			for _, repository := range []string{unspaced, spaced} {
				content, readError := os.ReadFile(filepath.Join(repository, "marker.txt"))
				result, gitError := gitExecutor.ExecuteGit(context.Background(), execshell.CommandDetails{
					WorkingDirectory: repository, Arguments: []string{"diff", "--cached", "--name-only", "-z"},
				})
				require.NoError(t, gitError)
				if repository == unspaced && !selectBoth {
					require.ErrorIs(t, readError, os.ErrNotExist, "unselected sibling must remain unchanged")
					require.Empty(t, result.StandardOutput)
					continue
				}
				require.NoError(t, readError)
				require.Equal(t, "selected", string(content))
				require.Equal(t, "marker.txt\x00", result.StandardOutput)
			}
		})
	}
}

func TestWorkflowWhitespaceRepositoryStateRemainsIsolated(t *testing.T) {
	first := &RepositoryState{Path: filepath.Join(t.TempDir(), "repository")}
	second := &RepositoryState{Path: first.Path + " "}
	base := &Environment{Variables: NewVariableStore(), sharedState: &environmentSharedState{}}
	firstEnvironment := cloneEnvironmentForRepository(base, &State{Repositories: []*RepositoryState{first}})
	secondEnvironment := cloneEnvironmentForRepository(base, &State{Repositories: []*RepositoryState{second}})

	t.Run("work_items", func(t *testing.T) {
		require.Len(t, buildRepositoryWorkItems([]*RepositoryState{first, second}), 2)
		var visited []string
		require.NoError(t, iterateRepositories(&State{Repositories: []*RepositoryState{first, second}}, func(repository *RepositoryState) error {
			visited = append(visited, repository.Path)
			return nil
		}))
		require.Equal(t, []string{first.Path, second.Path}, visited)
		require.Equal(t, []string{first.Path, second.Path}, collectAuditRoots(&State{Repositories: []*RepositoryState{first, second}}, nil))
	})
	t.Run("capture", func(t *testing.T) {
		name := VariableName("initial_branch")
		firstEnvironment.StoreCaptureValue(name, "first", false)
		secondEnvironment.StoreCaptureValue(name, "second", false)
		value, exists := secondEnvironment.CapturedValue(name)
		require.True(t, exists)
		require.Equal(t, "second", value)
	})
	t.Run("mutations", func(t *testing.T) {
		firstEnvironment.RecordMutatedFile(first, "first.txt")
		require.False(t, secondEnvironment.WorkflowChangesDetected(second))
		require.Empty(t, secondEnvironment.ConsumeMutatedFiles(second))
		secondEnvironment.RecordMutatedFile(second, " second.txt ")
		require.Equal(t, []string{"first.txt"}, firstEnvironment.ConsumeMutatedFiles(first))
		require.Equal(t, []string{" second.txt "}, secondEnvironment.ConsumeMutatedFiles(second))
	})
	t.Run("step_outcomes", func(t *testing.T) {
		firstEnvironment.beginStep(first.Path, "edit")
		secondEnvironment.beginStep(second.Path, "edit")
		firstEnvironment.observeStepEvent(shared.Event{RepositoryPath: first.Path, Level: shared.EventLevelError, Details: map[string]string{"step": "edit"}})
		outcome, exists := secondEnvironment.readStepOutcome(second.Path, "edit")
		require.True(t, exists)
		require.Equal(t, stepOutcomeUnknown, outcome.kind)
	})
	t.Run("default_command_directory", func(t *testing.T) {
		require.Equal(t, second.Path, resolveCommandWorkingDirectory(second.Path, ""))
	})
	t.Run("explicit_command_directory", func(t *testing.T) {
		for _, directory := range []string{second.Path, "{{ .Repository.Path }}"} {
			executor := &recordingShellExecutor{clean: true, branch: "main"}
			operation, err := buildCommandRunOperation(map[string]any{
				"command": []any{"go", "version"}, "working_directory": directory,
			})
			require.NoError(t, err)
			err = operation.Execute(context.Background(), &Environment{GitExecutor: executor}, &State{Repositories: []*RepositoryState{second}})
			require.NoError(t, err)
			require.Len(t, executor.commands, 1)
			require.Equal(t, second.Path, executor.commands[0].Details.WorkingDirectory)
		}
	})
	t.Run("failure_event_identity", func(t *testing.T) {
		recorder := &pathIdentityEventRecorder{}
		environment := &Environment{
			State:    &State{Repositories: []*RepositoryState{first, second}},
			Reporter: shared.NewStructuredReporter(io.Discard, io.Discard, shared.WithEventFormatter(recorder)),
		}
		err := repoerrors.WrapMessage(repoerrors.OperationCommandRun, second.Path, repoerrors.ErrExecutorDependenciesMissing, "unavailable")
		require.True(t, logRepositoryOperationError(environment, err))
		require.Len(t, recorder.events, 1)
		require.Equal(t, second.Path, recorder.events[0].RepositoryPath)
		require.Equal(t, second.Path, recorder.events[0].RepositoryIdentifier)
	})
}

func TestWorkflowSafeguardsUseExactRepositoryPath(t *testing.T) {
	root := t.TempDir()
	selected := filepath.Join(root, "repository ")
	output, err := exec.Command("git", "init", "--initial-branch=main", selected).CombinedOutput()
	require.NoError(t, err, string(output))
	marker, err := os.Create(filepath.Join(selected, "selected-only"))
	require.NoError(t, err)
	require.NoError(t, marker.Close())
	allowed, _, err := EvaluateSafeguards(context.Background(), &Environment{FileSystem: filesystem.OSFileSystem{}}, &RepositoryState{Path: selected}, map[string]any{"paths": []string{"selected-only"}})
	require.NoError(t, err)
	require.True(t, allowed)
}
