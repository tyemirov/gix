package workflow

import (
	"strings"
	"text/template"
	"text/template/parse"
)

// RequiresRepositoryMetadata reports whether a plan needs forge inspection.
func RequiresRepositoryMetadata(nodes []*OperationNode) bool {
	for _, node := range nodes {
		if node == nil || node.Operation == nil {
			continue
		}
		switch operation := node.Operation.(type) {
		case *TaskOperation:
			for _, task := range operation.tasks {
				if taskRequiresRepositoryMetadata(task) {
					return true
				}
			}
		case *ProtocolConversionOperation, *commandRunOperation, *gitStageOperation, *gitCommitOperation, *gitStageCommitOperation:
			continue
		default:
			return true
		}
	}
	return false
}

func taskRequiresRepositoryMetadata(task TaskDefinition) bool {
	planner := taskPlanner{task: task}
	branchName := task.Branch.NameTemplate
	if strings.TrimSpace(branchName) == "" {
		branchName = planner.defaultBranchName()
	}
	startPoint := task.Branch.StartPointTemplate
	if strings.TrimSpace(startPoint) == "" {
		startPoint = "{{ .Repository.DefaultBranch }}"
	}
	plan := taskPlan{task: task, branchName: branchName, startPoint: startPoint, commitMessage: task.Commit.MessageTemplate}
	if len(task.Files) > 0 {
		plan.fileChanges = []taskFileChange{{apply: true}}
	}
	if task.PullRequest != nil {
		plan.pullRequest = &taskPlanPullRequest{}
	}
	for _, action := range task.Actions {
		plan.actions = append(plan.actions, taskAction{actionType: action.Type, parameters: action.Options})
	}
	actions, err := planner.buildWorkflowSteps(plan)
	if err != nil {
		return true
	}
	for _, action := range actions {
		if taskActionRequiresRepositoryMetadata(action, task.Files) {
			return true
		}
	}
	return false
}

func taskActionRequiresRepositoryMetadata(action workflowAction, files []TaskFileDefinition) bool {
	switch action := action.(type) {
	case branchPrepareAction:
		return repositoryTemplateReference(action.branchName) || repositoryTemplateReference(action.startPoint)
	case filesApplyAction, gitStageAction:
		return taskFilesRequireRepositoryMetadata(files)
	case gitStageCommitAction:
		return taskFilesRequireRepositoryMetadata(files) || repositoryTemplateReference(action.message)
	case gitCommitAction:
		return repositoryTemplateReference(action.message)
	case gitPushAction:
		return repositoryTemplateReference(action.branch) || repositoryTemplateReference(action.remote)
	case pullRequestAction, pullRequestOpenAction:
		return true
	case customTaskAction:
		switch strings.ToLower(strings.TrimSpace(action.task.actionType)) {
		case taskActionFileReplace, taskActionHistoryPurge, "branch.sync":
			return repositoryMetadataInOptions(action.task.parameters)
		default:
			return true
		}
	default:
		return true
	}
}

func taskFilesRequireRepositoryMetadata(files []TaskFileDefinition) bool {
	for _, file := range files {
		if repositoryTemplateReference(file.PathTemplate) || repositoryTemplateReference(file.ContentTemplate) || repositoryTemplateReference(file.ModeTemplate) {
			return true
		}
		for _, replacement := range file.Replacements {
			if repositoryTemplateReference(replacement.FromTemplate) || repositoryTemplateReference(replacement.ToTemplate) {
				return true
			}
		}
	}
	return false
}

func repositoryMetadataInOptions(value any) bool {
	switch value := value.(type) {
	case string:
		return repositoryTemplateReference(value)
	case map[string]any:
		for _, entry := range value {
			if repositoryMetadataInOptions(entry) {
				return true
			}
		}
	case []any:
		for _, entry := range value {
			if repositoryMetadataInOptions(entry) {
				return true
			}
		}
	case []string:
		for _, entry := range value {
			if repositoryTemplateReference(entry) {
				return true
			}
		}
	}
	return false
}

func repositoryTemplateReference(value string) bool {
	if !strings.Contains(value, "{{") {
		return false
	}
	parsed, err := template.New("repository metadata").Parse(value)
	if err != nil {
		return true
	}
	for _, definition := range parsed.Templates() {
		if repositoryTemplateNodeReference(definition.Tree.Root) {
			return true
		}
	}
	return false
}

func repositoryTemplateNodeReference(node parse.Node) bool {
	switch node := node.(type) {
	case *parse.ListNode:
		if node == nil {
			return false
		}
		for _, child := range node.Nodes {
			if repositoryTemplateNodeReference(child) {
				return true
			}
		}
	case *parse.ActionNode:
		return repositoryTemplateNodeReference(node.Pipe)
	case *parse.PipeNode:
		if node == nil {
			return false
		}
		for _, command := range node.Cmds {
			if repositoryTemplateNodeReference(command) {
				return true
			}
		}
	case *parse.CommandNode:
		for _, argument := range node.Args {
			if repositoryTemplateNodeReference(argument) {
				return true
			}
		}
	case *parse.FieldNode:
		return len(node.Ident) > 0 && node.Ident[0] == "Repository"
	case *parse.DotNode:
		return true
	case *parse.VariableNode:
		return len(node.Ident) > 0 && node.Ident[0] == "$" && (len(node.Ident) == 1 || node.Ident[1] == "Repository")
	case *parse.ChainNode:
		return repositoryTemplateNodeReference(node.Node)
	case *parse.IfNode:
		return repositoryTemplateBranchReference(&node.BranchNode)
	case *parse.WithNode:
		return repositoryTemplateBranchReference(&node.BranchNode)
	case *parse.RangeNode:
		return repositoryTemplateBranchReference(&node.BranchNode)
	case *parse.TemplateNode:
		return repositoryTemplateNodeReference(node.Pipe)
	}
	return false
}

func repositoryTemplateBranchReference(node *parse.BranchNode) bool {
	return repositoryTemplateNodeReference(node.Pipe) || repositoryTemplateNodeReference(node.List) || repositoryTemplateNodeReference(node.ElseList)
}
