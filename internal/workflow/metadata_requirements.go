package workflow

import (
	"maps"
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
		case *commandRunOperation:
			if repositoryTemplateReference(operation.workingDirectoryTemplate) || repositoryTemplatesReference(operation.commandArguments) {
				return true
			}
		case *gitStageOperation:
			if repositoryTemplatesReference(operation.paths) {
				return true
			}
		case *gitCommitOperation:
			if repositoryTemplateReference(operation.messageTemplate) {
				return true
			}
		case *gitStageCommitOperation:
			if repositoryTemplatesReference(operation.paths) || repositoryTemplateReference(operation.messageTemplate) {
				return true
			}
		case *ProtocolConversionOperation:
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
		return repositoryTemplatesReference(value)
	}
	return false
}

func repositoryTemplatesReference(values []string) bool {
	for _, value := range values {
		if repositoryTemplateReference(value) {
			return true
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
	inspector := templateMetadataInspection{templates: parsed, visited: make(map[templateInvocation]struct{})}
	return inspector.inspectTemplate(parsed.Name(), templateRootValue)
}

type templateValueScope uint8

const (
	templateLocalValue templateValueScope = iota
	templateRootValue
	templateRepositoryValue
	templateForgeValue
)

type templateInvocation struct {
	name string
	dot  templateValueScope
}

type templateMetadataInspection struct {
	templates *template.Template
	visited   map[templateInvocation]struct{}
}

func (inspection *templateMetadataInspection) inspectTemplate(name string, dot templateValueScope) bool {
	invocation := templateInvocation{name: name, dot: dot}
	if _, seen := inspection.visited[invocation]; seen {
		return false
	}
	definition := inspection.templates.Lookup(name)
	if definition == nil || definition.Tree == nil {
		return false
	}
	inspection.visited[invocation] = struct{}{}
	return inspection.inspectList(definition.Tree.Root, dot, map[string]templateValueScope{"$": dot})
}

func (inspection *templateMetadataInspection) inspectList(list *parse.ListNode, dot templateValueScope, variables map[string]templateValueScope) bool {
	if list == nil {
		return false
	}
	for _, node := range list.Nodes {
		switch node := node.(type) {
		case *parse.ActionNode:
			value := templateExpressionScope(node.Pipe, dot, variables)
			if len(node.Pipe.Decl) == 0 {
				if value != templateLocalValue {
					return true
				}
			} else if bindTemplateVariables(node.Pipe, value, variables) {
				return true
			}
		case *parse.IfNode:
			if inspection.inspectBranch(&node.BranchNode, dot, variables, false) {
				return true
			}
		case *parse.WithNode:
			if inspection.inspectBranch(&node.BranchNode, dot, variables, true) {
				return true
			}
		case *parse.RangeNode:
			if inspection.inspectBranch(&node.BranchNode, dot, variables, true) {
				return true
			}
		case *parse.TemplateNode:
			value := templateExpressionScope(node.Pipe, dot, variables)
			if value == templateForgeValue || inspection.inspectTemplate(node.Name, value) {
				return true
			}
		}
	}
	return false
}

func (inspection *templateMetadataInspection) inspectBranch(node *parse.BranchNode, dot templateValueScope, variables map[string]templateValueScope, rebindDot bool) bool {
	value := templateExpressionScope(node.Pipe, dot, variables)
	branchVariables := maps.Clone(variables)
	if bindTemplateVariables(node.Pipe, value, branchVariables) {
		return true
	}
	bodyDot := dot
	if rebindDot {
		bodyDot = value
	}
	return inspection.inspectList(node.List, bodyDot, maps.Clone(branchVariables)) || inspection.inspectList(node.ElseList, dot, branchVariables)
}

func bindTemplateVariables(pipe *parse.PipeNode, value templateValueScope, variables map[string]templateValueScope) bool {
	if value == templateForgeValue {
		return true
	}
	if pipe.IsAssign {
		// An assignment can escape the current branch through an outer variable.
		return value != templateLocalValue
	}
	for _, variable := range pipe.Decl {
		variables[variable.Ident[0]] = value
	}
	return false
}

func templateExpressionScope(node parse.Node, dot templateValueScope, variables map[string]templateValueScope) templateValueScope {
	switch node := node.(type) {
	case *parse.PipeNode:
		if node == nil {
			return templateLocalValue
		}
		if len(node.Cmds) == 1 && len(node.Cmds[0].Args) == 1 {
			return templateExpressionScope(node.Cmds[0].Args[0], dot, variables)
		}
		for _, command := range node.Cmds {
			for _, argument := range command.Args {
				// A function can use any field of a value passed to it.
				if templateExpressionScope(argument, dot, variables) != templateLocalValue {
					return templateForgeValue
				}
			}
		}
	case *parse.FieldNode:
		return templateFieldScope(dot, node.Ident)
	case *parse.DotNode:
		return dot
	case *parse.VariableNode:
		return templateFieldScope(variables[node.Ident[0]], node.Ident[1:])
	case *parse.ChainNode:
		return templateFieldScope(templateExpressionScope(node.Node, dot, variables), node.Field)
	}
	return templateLocalValue
}

func templateFieldScope(value templateValueScope, fields []string) templateValueScope {
	for _, field := range fields {
		switch value {
		case templateRootValue:
			if field != "Repository" {
				return templateLocalValue
			}
			value = templateRepositoryValue
		case templateRepositoryValue:
			switch field {
			case "Path", "PathDepth", "InitialClean", "HasNestedRepositories":
				return templateLocalValue
			default:
				return templateForgeValue
			}
		default:
			return value
		}
	}
	return value
}
