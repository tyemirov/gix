package workflow

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"text/template"
)

// ParseTaskFileMode constructs a supported file handling mode.
func ParseTaskFileMode(raw string) (TaskFileMode, error) {
	return parseTaskFileMode(raw)
}

// buildTaskOperation constructs a TaskOperation from declarative options.
func buildTaskOperation(options map[string]any) (Operation, error) {
	reader := newOptionReader(options)

	llmConfiguration, llmConfigurationErr := buildTaskLLMConfiguration(reader)
	if llmConfigurationErr != nil {
		return nil, llmConfigurationErr
	}

	entries, exists, err := reader.mapSlice(optionTasksKeyConstant)
	if err != nil {
		return nil, err
	}
	if !exists || len(entries) == 0 {
		return nil, errors.New("tasks apply step requires at least one task entry")
	}

	tasks := make([]TaskDefinition, 0, len(entries))
	for _, entry := range entries {
		task, buildError := buildTaskDefinition(entry)
		if buildError != nil {
			return nil, buildError
		}
		tasks = append(tasks, task)
	}

	operation := &TaskOperation{
		tasks:            tasks,
		llmConfiguration: llmConfiguration,
		repositoryScoped: isRepositoryScopedTaskOperation(tasks),
	}
	operation.attachLLMConfiguration()
	return operation, nil
}

func buildTaskDefinition(raw map[string]any) (TaskDefinition, error) {
	if _, legacy := raw[optionTaskCommitMessageKeyConstant]; legacy {
		return TaskDefinition{}, errors.New("task commit_message is unsupported, use commit.message")
	}
	if err := validateWorkflowSafeguards(raw); err != nil {
		return TaskDefinition{}, err
	}
	reader := newOptionReader(raw)
	if err := reader.requireKnown(optionTaskNameKeyConstant, optionTaskEnsureCleanKeyConstant, optionTaskEnsureCleanVariableKeyConstant, optionTaskBranchKeyConstant, optionTaskFilesKeyConstant, optionTaskCommitKeyConstant, optionTaskPullRequestKeyConstant, optionTaskActionsKeyConstant, optionTaskSafeguardsKeyConstant, optionTaskStepsKeyConstant); err != nil {
		return TaskDefinition{}, err
	}

	name, nameExists, nameError := reader.stringValue(optionTaskNameKeyConstant)
	if nameError != nil {
		return TaskDefinition{}, nameError
	}
	if !nameExists || len(name) == 0 {
		return TaskDefinition{}, errors.New("task name must be provided")
	}

	ensureClean, ensureCleanExists, ensureCleanError := reader.boolValue(optionTaskEnsureCleanKeyConstant)
	if ensureCleanError != nil {
		return TaskDefinition{}, ensureCleanError
	}
	if !ensureCleanExists {
		ensureClean = true
	}

	ensureCleanVariable, ensureCleanVariableExists, ensureCleanVariableError := reader.stringValue(optionTaskEnsureCleanVariableKeyConstant)
	if ensureCleanVariableError != nil {
		return TaskDefinition{}, ensureCleanVariableError
	}
	ensureCleanVariable = strings.TrimSpace(ensureCleanVariable)
	if ensureCleanVariableExists && len(ensureCleanVariable) == 0 {
		return TaskDefinition{}, errors.New("ensure_clean_variable cannot be blank when provided")
	}

	branchDefinition, branchError := buildTaskBranchDefinition(reader)
	if branchError != nil {
		return TaskDefinition{}, branchError
	}

	files, filesError := buildTaskFiles(reader)
	if filesError != nil {
		return TaskDefinition{}, filesError
	}
	actions, actionsError := buildTaskActions(reader)
	if actionsError != nil {
		return TaskDefinition{}, actionsError
	}
	if len(files) == 0 && len(actions) == 0 {
		return TaskDefinition{}, fmt.Errorf("task %s must declare at least one file or action", name)
	}

	commitDefinition, commitError := buildTaskCommitDefinition(reader)
	if commitError != nil {
		return TaskDefinition{}, commitError
	}

	pullRequestDefinition, pullRequestError := buildTaskPullRequestDefinition(reader)
	if pullRequestError != nil {
		return TaskDefinition{}, pullRequestError
	}

	safeguards, _, safeguardsError := reader.mapValue(optionTaskSafeguardsKeyConstant)
	if safeguardsError != nil {
		return TaskDefinition{}, safeguardsError
	}

	stepValues, stepsExists, stepsError := reader.stringSlice(optionTaskStepsKeyConstant)
	if stepsError != nil {
		return TaskDefinition{}, stepsError
	}
	var executionSteps []taskExecutionStep
	if stepsExists {
		executionSteps = make([]taskExecutionStep, 0, len(stepValues))
		for _, rawStep := range stepValues {
			if len(rawStep) == 0 {
				continue
			}
			step, parseError := parseTaskExecutionStep(rawStep)
			if parseError != nil {
				return TaskDefinition{}, parseError
			}
			executionSteps = append(executionSteps, step)
		}
	}

	return TaskDefinition{
		Name:                name,
		EnsureClean:         ensureClean,
		EnsureCleanVariable: ensureCleanVariable,
		Branch:              branchDefinition,
		Files:               files,
		Actions:             actions,
		Commit:              commitDefinition,
		PullRequest:         pullRequestDefinition,
		Safeguards:          safeguards,
		Steps:               executionSteps,
	}, nil
}

func buildTaskBranchDefinition(reader optionReader) (TaskBranchDefinition, error) {
	branchOptions, exists, err := reader.mapValue(optionTaskBranchKeyConstant)
	if err != nil {
		return TaskBranchDefinition{}, err
	}
	if !exists {
		return TaskBranchDefinition{PushRemote: defaultTaskPushRemote}, nil
	}

	branchReader := newOptionReader(branchOptions)
	if err := branchReader.requireKnown(optionTaskBranchNameKeyConstant, optionTaskBranchStartPointKeyConstant, optionTaskBranchPushRemoteKeyConstant); err != nil {
		return TaskBranchDefinition{}, err
	}
	nameTemplate, _, nameError := branchReader.stringValue(optionTaskBranchNameKeyConstant)
	if nameError != nil {
		return TaskBranchDefinition{}, nameError
	}
	startPointTemplate, _, startPointError := branchReader.stringValue(optionTaskBranchStartPointKeyConstant)
	if startPointError != nil {
		return TaskBranchDefinition{}, startPointError
	}
	pushRemote, pushRemoteExists, pushRemoteError := branchReader.stringValue(optionTaskBranchPushRemoteKeyConstant)
	if pushRemoteError != nil {
		return TaskBranchDefinition{}, pushRemoteError
	}
	if !pushRemoteExists || len(pushRemote) == 0 {
		pushRemote = defaultTaskPushRemote
	}

	return TaskBranchDefinition{
		NameTemplate:       nameTemplate,
		StartPointTemplate: startPointTemplate,
		PushRemote:         pushRemote,
	}, nil
}

func buildTaskFiles(reader optionReader) ([]TaskFileDefinition, error) {
	fileEntries, exists, err := reader.mapSlice(optionTaskFilesKeyConstant)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, nil
	}

	files := make([]TaskFileDefinition, 0, len(fileEntries))
	for _, entry := range fileEntries {
		fileReader := newOptionReader(entry)
		if err := fileReader.requireKnown(optionTaskFilePathKeyConstant, optionTaskFileContentKeyConstant, optionTaskFileModeKeyConstant, optionTaskFilePermissionsKeyConstant, optionTaskFileReplacementsKeyConstant); err != nil {
			return nil, err
		}
		pathTemplate, pathExists, pathError := fileReader.rawStringValue(optionTaskFilePathKeyConstant)
		if pathError != nil {
			return nil, pathError
		}
		if !pathExists || len(pathTemplate) == 0 {
			return nil, errors.New("file path must be provided")
		}
		if !strings.Contains(pathTemplate, "{{") && !filepath.IsLocal(pathTemplate) {
			return nil, fmt.Errorf("file path %q must stay inside the repository", pathTemplate)
		}

		contentTemplate, _, contentError := fileReader.rawStringValue(optionTaskFileContentKeyConstant)
		if contentError != nil {
			return nil, contentError
		}

		modeValue, modeExists, modeError := fileReader.stringValue(optionTaskFileModeKeyConstant)
		if modeError != nil {
			return nil, modeError
		}
		mode := TaskFileModeOverwrite
		modeTemplate := ""
		if modeExists {
			if strings.Contains(modeValue, "{{") {
				if _, err := template.New("file handling mode").Parse(modeValue); err != nil {
					return nil, fmt.Errorf("file handling mode: %w", err)
				}
				modeTemplate = modeValue
			} else {
				mode, modeError = parseTaskFileMode(modeValue)
				if modeError != nil {
					return nil, modeError
				}
			}
		}

		permissionsValue, permissionsExists, permissionsError := fileReader.intValue(optionTaskFilePermissionsKeyConstant)
		if permissionsError != nil {
			return nil, permissionsError
		}
		permissions := defaultTaskFilePermissions
		if permissionsExists {
			permissions = fs.FileMode(permissionsValue)
		}

		replacements, replacementsError := buildTaskFileReplacements(fileReader)
		if replacementsError != nil {
			return nil, replacementsError
		}

		files = append(files, TaskFileDefinition{
			PathTemplate:    pathTemplate,
			ContentTemplate: contentTemplate,
			Mode:            mode,
			ModeTemplate:    modeTemplate,
			Permissions:     permissions,
			Replacements:    replacements,
		})
	}

	return files, nil
}

func buildTaskFileReplacements(reader optionReader) ([]TaskReplacementDefinition, error) {
	replacementEntries, exists, err := reader.mapSlice(optionTaskFileReplacementsKeyConstant)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, nil
	}

	replacements := make([]TaskReplacementDefinition, 0, len(replacementEntries))
	for _, entry := range replacementEntries {
		replacementReader := newOptionReader(entry)
		fromValue, fromExists, fromError := replacementReader.stringValue(optionTaskReplacementFromKeyConstant)
		if fromError != nil {
			return nil, fromError
		}
		if !fromExists || len(strings.TrimSpace(fromValue)) == 0 {
			return nil, errors.New("replacement requires 'from' value")
		}

		toValue, toExists, toError := replacementReader.stringValue(optionTaskReplacementToKeyConstant)
		if toError != nil {
			return nil, toError
		}
		if !toExists {
			toValue = ""
		}

		replacements = append(replacements, TaskReplacementDefinition{
			FromTemplate: fromValue,
			ToTemplate:   toValue,
		})
	}

	return replacements, nil
}

func buildTaskActions(reader optionReader) ([]TaskActionDefinition, error) {
	actionEntries, exists, err := reader.mapSlice(optionTaskActionsKeyConstant)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, nil
	}

	actions := make([]TaskActionDefinition, 0, len(actionEntries))
	for _, entry := range actionEntries {
		actionReader := newOptionReader(entry)
		actionType, typeExists, typeError := actionReader.stringValue(optionTaskActionTypeKeyConstant)
		if typeError != nil {
			return nil, typeError
		}
		if !typeExists || len(strings.TrimSpace(actionType)) == 0 {
			return nil, errors.New("action type must be provided")
		}

		options, _, optionsError := actionReader.mapValue(optionTaskActionOptionsKeyConstant)
		if optionsError != nil {
			return nil, optionsError
		}
		actions = append(actions, TaskActionDefinition{Type: actionType, Options: options})
	}
	return actions, nil
}

func buildTaskCommitDefinition(reader optionReader) (TaskCommitDefinition, error) {
	values, exists, err := reader.mapValue(optionTaskCommitKeyConstant)
	if err != nil {
		return TaskCommitDefinition{}, err
	}
	if !exists {
		return TaskCommitDefinition{}, nil
	}
	for key := range values {
		if key != optionTaskCommitNestedMessageKeyConstant {
			return TaskCommitDefinition{}, fmt.Errorf("unknown task commit field %q", key)
		}
	}
	message, _, err := newOptionReader(values).stringValue(optionTaskCommitNestedMessageKeyConstant)
	if err != nil {
		return TaskCommitDefinition{}, err
	}
	return TaskCommitDefinition{MessageTemplate: message}, nil
}

func buildTaskPullRequestDefinition(reader optionReader) (*TaskPullRequestDefinition, error) {
	prOptions, exists, err := reader.mapValue(optionTaskPullRequestKeyConstant)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, nil
	}

	prReader := newOptionReader(prOptions)
	titleTemplate, _, titleError := prReader.stringValue(optionTaskPRTitleKeyConstant)
	if titleError != nil {
		return nil, titleError
	}

	bodyTemplate, _, bodyError := prReader.stringValue(optionTaskPRBodyKeyConstant)
	if bodyError != nil {
		return nil, bodyError
	}

	baseTemplate, _, baseError := prReader.stringValue(optionTaskPRBaseKeyConstant)
	if baseError != nil {
		return nil, baseError
	}

	draft, _, draftError := prReader.boolValue(optionTaskPRDraftKeyConstant)
	if draftError != nil {
		return nil, draftError
	}

	return &TaskPullRequestDefinition{
		TitleTemplate: titleTemplate,
		BodyTemplate:  bodyTemplate,
		BaseTemplate:  baseTemplate,
		Draft:         draft,
	}, nil
}

func parseTaskFileMode(raw string) (TaskFileMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(taskFileModeOverwrite):
		return TaskFileModeOverwrite, nil
	case string(taskFileModeSkipIfExists):
		return TaskFileModeSkipIfExists, nil
	case string(taskFileModeAppendIfMissing):
		return TaskFileModeAppendIfMissing, nil
	case string(taskFileModeReplace):
		return TaskFileModeReplace, nil
	default:
		return "", fmt.Errorf("unsupported file handling mode %q", raw)
	}
}

func parseTaskExecutionStep(raw string) (taskExecutionStep, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(taskExecutionStepBranchPrepare):
		return taskExecutionStepBranchPrepare, nil
	case string(taskExecutionStepFilesApply):
		return taskExecutionStepFilesApply, nil
	case string(taskExecutionStepGitStage):
		return taskExecutionStepGitStage, nil
	case string(taskExecutionStepGitCommit):
		return taskExecutionStepGitCommit, nil
	case string(taskExecutionStepGitStageCommit):
		return taskExecutionStepGitStageCommit, nil
	case string(taskExecutionStepGitPush):
		return taskExecutionStepGitPush, nil
	case string(taskExecutionStepPullRequest):
		return taskExecutionStepPullRequest, nil
	case string(taskExecutionStepPullRequestOpen):
		return taskExecutionStepPullRequestOpen, nil
	case string(taskExecutionStepCustomActions):
		return taskExecutionStepCustomActions, nil
	default:
		return "", fmt.Errorf("invalid task step %q", raw)
	}
}
