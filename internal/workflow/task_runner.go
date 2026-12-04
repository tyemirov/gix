package workflow

import (
	"context"
	"time"
)

// TaskRunner orchestrates task execution for imperative callers.
type TaskRunner struct {
	dependencies Dependencies
}

// NewTaskRunner constructs a TaskRunner with the provided dependencies.
func NewTaskRunner(dependencies Dependencies) TaskRunner {
	return TaskRunner{dependencies: dependencies}
}

// Run executes the supplied task definitions across the provided repository roots.
func (runner TaskRunner) Run(ctx context.Context, roots []string, definitions []TaskDefinition, options RuntimeOptions) (ExecutionOutcome, error) {
	return runner.run(ctx, roots, definitions, options, repositorySelectionDiscovery)
}

// RunExact executes the supplied tasks with the given worktree roots as the complete selection.
func (runner TaskRunner) RunExact(ctx context.Context, paths []string, definitions []TaskDefinition, options RuntimeOptions) (ExecutionOutcome, error) {
	return runner.run(ctx, paths, definitions, options, repositorySelectionExact)
}

func (runner TaskRunner) run(ctx context.Context, roots []string, definitions []TaskDefinition, options RuntimeOptions, selection repositorySelection) (ExecutionOutcome, error) {
	if len(definitions) == 0 {
		now := time.Now()
		return ExecutionOutcome{StartTime: now, EndTime: now}, nil
	}

	operation, err := buildTaskOperation((TasksApplyDefinition{Tasks: definitions}).Options())
	if err != nil {
		return ExecutionOutcome{}, err
	}
	executor := NewExecutor([]Operation{operation}, runner.dependencies)
	return executor.execute(ctx, roots, options, selection)
}
