package workflow

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/tyemirov/gix/internal/audit"
	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/githubcli"
	"github.com/tyemirov/gix/internal/gitrepo"
	repoerrors "github.com/tyemirov/gix/internal/repos/errors"
	"github.com/tyemirov/gix/internal/repos/prompt"
	"github.com/tyemirov/gix/internal/repos/shared"
	pathutils "github.com/tyemirov/gix/internal/utils/path"
)

const (
	workflowExecutorDependenciesMessage = "workflow executor requires repository discovery, git, and GitHub dependencies"
	workflowExecutorMissingRootsMessage = "workflow executor requires at least one repository root"
	workflowRepositoryLoadErrorTemplate = "failed to inspect repositories: %w"
	workflowDiscoveryStepNameConstant   = "discovery"
	workflowDiscoveryOutcomeConstant    = "ok"
	workflowDiscoveryReasonConstant     = "discovered"
	workflowDiscoverySkippedOutcome     = "skipped"
	workflowDiscoveryMissingOwnerReason = "owning worktree has no GitHub inspection"
)

// Dependencies configures shared collaborators for workflow execution.
type Dependencies struct {
	Logger                  *zap.Logger
	RepositoryDiscoverer    shared.RepositoryDiscoverer
	GitExecutor             shared.GitExecutor
	RepositoryManager       shared.GitRepositoryManager
	GitHubClient            *githubcli.Client
	GitHubMetadataResolver  shared.GitHubMetadataResolver
	FileSystem              shared.FileSystem
	Prompter                shared.ConfirmationPrompter
	Output                  io.Writer
	Errors                  io.Writer
	HumanReadableLogging    bool
	DisableWorkflowLogging  bool
	ReporterOptions         []shared.ReporterOption
	DisableHeaderDecoration bool
	// SuppressOperationFailureOutput leaves operation failures in returned errors without echoing them to Errors.
	SuppressOperationFailureOutput bool
}

// RuntimeOptions captures user-provided execution modifiers.
type RuntimeOptions struct {
	AssumeYes                            bool
	IncludeNestedRepositories            bool
	ProcessRepositoriesByDescendingDepth bool
	CaptureInitialWorktreeStatus         bool
	WorkflowParallelism                  int
	// SkipRepositoryMetadata disables GitHub metadata resolution during repository inspections.
	SkipRepositoryMetadata bool
	Variables              map[string]string
}

// Executor coordinates workflow operation execution.
type Executor struct {
	nodes        []*OperationNode
	dependencies Dependencies
}

type repositorySelection uint8

const (
	repositorySelectionDiscovery repositorySelection = iota
	repositorySelectionExact
)

type operationFailureError struct {
	message string
	cause   error
}

func (failure operationFailureError) Error() string {
	return failure.message
}

func (failure operationFailureError) Unwrap() error {
	return failure.cause
}

type recordedOperationFailure struct {
	name    string
	err     error
	message string
}

func collectOperationErrors(err error) []error {
	if err == nil {
		return nil
	}

	type multiUnwrapper interface{ Unwrap() []error }
	type singleUnwrapper interface{ Unwrap() error }

	if _, ok := err.(repoerrors.OperationError); ok {
		return []error{err}
	}

	if multi, ok := err.(multiUnwrapper); ok {
		children := multi.Unwrap()
		results := make([]error, 0, len(children))
		for _, child := range children {
			results = append(results, collectOperationErrors(child)...)
		}
		return results
	}

	if single, ok := err.(singleUnwrapper); ok {
		child := single.Unwrap()
		if child != nil && containsRepositoryOperationError(child) {
			return collectOperationErrors(child)
		}
	}

	return []error{err}
}

func containsRepositoryOperationError(err error) bool {
	var operationError repoerrors.OperationError
	return errors.As(err, &operationError)
}

// NewExecutor constructs an Executor instance from the provided operations, preserving sequential execution semantics.
func NewExecutor(operations []Operation, dependencies Dependencies) *Executor {
	nodes := make([]*OperationNode, 0, len(operations))
	var previousName string

	for operationIndex := range operations {
		operation := operations[operationIndex]
		if operation == nil {
			continue
		}

		baseName := strings.TrimSpace(operation.Name())
		if len(baseName) == 0 {
			baseName = "step"
		}
		stepName := fmt.Sprintf("%s-%d", baseName, operationIndex+1)

		node := &OperationNode{
			Name:      stepName,
			Operation: operation,
		}
		if len(previousName) > 0 {
			node.Dependencies = []string{previousName}
		}

		nodes = append(nodes, node)
		previousName = stepName
	}

	return NewExecutorFromNodes(nodes, dependencies)
}

// NewExecutorFromNodes constructs an Executor using pre-built operation nodes.
func NewExecutorFromNodes(nodes []*OperationNode, dependencies Dependencies) *Executor {
	if dependencies.GitHubMetadataResolver == nil && dependencies.GitHubClient != nil {
		dependencies.GitHubMetadataResolver = dependencies.GitHubClient
	}
	cloned := make([]*OperationNode, len(nodes))
	copy(cloned, nodes)
	return &Executor{nodes: cloned, dependencies: dependencies}
}

// Execute orchestrates workflow operations across discovered repositories.
func (executor *Executor) Execute(executionContext context.Context, roots []string, runtimeOptions RuntimeOptions) (ExecutionOutcome, error) {
	return executor.execute(executionContext, roots, runtimeOptions, repositorySelectionDiscovery)
}

// ExecuteExact runs the workflow with the supplied worktree roots as its complete selection.
func (executor *Executor) ExecuteExact(executionContext context.Context, paths []string, runtimeOptions RuntimeOptions) (ExecutionOutcome, error) {
	return executor.execute(executionContext, paths, runtimeOptions, repositorySelectionExact)
}

func (executor *Executor) execute(executionContext context.Context, roots []string, runtimeOptions RuntimeOptions, selection repositorySelection) (ExecutionOutcome, error) {
	outcome := ExecutionOutcome{
		StartTime: time.Now(),
	}
	localInspection := !RequiresRepositoryMetadata(executor.nodes)
	if localInspection {
		runtimeOptions.SkipRepositoryMetadata = true
	}

	requireGitHubClient := !runtimeOptions.SkipRepositoryMetadata
	requireDiscovery := selection == repositorySelectionDiscovery
	if (requireDiscovery && executor.dependencies.RepositoryDiscoverer == nil) || executor.dependencies.GitExecutor == nil || executor.dependencies.RepositoryManager == nil || (requireGitHubClient && executor.dependencies.GitHubMetadataResolver == nil) {
		return outcome, errors.New(workflowExecutorDependenciesMessage)
	}

	selectedRoots := roots
	if requireDiscovery {
		sanitizerConfiguration := pathutils.RepositoryPathSanitizerConfiguration{PruneNestedPaths: !runtimeOptions.IncludeNestedRepositories}
		repositoryPathSanitizer := pathutils.NewRepositoryPathSanitizerWithConfiguration(nil, sanitizerConfiguration)
		selectedRoots = repositoryPathSanitizer.Sanitize(roots)
	}
	if len(selectedRoots) == 0 {
		return outcome, errors.New(workflowExecutorMissingRootsMessage)
	}

	var metadataResolver audit.GitHubMetadataResolver
	if !runtimeOptions.SkipRepositoryMetadata {
		metadataResolver = executor.dependencies.GitHubMetadataResolver
	}

	auditService := audit.NewService(
		executor.dependencies.RepositoryDiscoverer,
		executor.dependencies.RepositoryManager,
		executor.dependencies.GitExecutor,
		metadataResolver,
		executor.dependencies.Output,
		executor.dependencies.Errors,
	)

	var repositoryStates []*RepositoryState
	var skippedSubdirectories []string
	var loadError error
	if requireDiscovery {
		repositoryStates, skippedSubdirectories, loadError = executor.discoverRepositoryStates(executionContext, selectedRoots, auditService, localInspection)
	} else {
		selectedRoots, repositoryStates, loadError = executor.loadExactRepositoryStates(executionContext, selectedRoots, auditService, localInspection)
	}
	if loadError != nil {
		return outcome, fmt.Errorf(workflowRepositoryLoadErrorTemplate, loadError)
	}

	if selection == repositorySelectionExact || runtimeOptions.IncludeNestedRepositories {
		markNestedRepositoryAncestors(repositoryStates)
	}

	if runtimeOptions.CaptureInitialWorktreeStatus {
		captureInitialCleanStatuses(executionContext, executor.dependencies.RepositoryManager, repositoryStates)
	}

	outcome.RepositoryCount = len(repositoryStates)

	if runtimeOptions.ProcessRepositoriesByDescendingDepth {
		sort.SliceStable(repositoryStates, func(firstIndex int, secondIndex int) bool {
			first := repositoryStates[firstIndex]
			second := repositoryStates[secondIndex]
			if first.PathDepth == second.PathDepth {
				return first.Path < second.Path
			}
			return first.PathDepth > second.PathDepth
		})
	}

	promptState := prompt.NewSessionState(runtimeOptions.AssumeYes)
	dispatchingPrompter := prompt.NewSessionPrompter(executor.dependencies.Prompter, promptState)

	state := &State{Roots: selectedRoots, Repositories: repositoryStates}
	reporterOutput := executor.dependencies.Output
	errorWriter := executor.dependencies.Errors
	if errorWriter == nil {
		errorWriter = reporterOutput
	}
	if !executor.dependencies.HumanReadableLogging || executor.dependencies.DisableWorkflowLogging {
		reporterOutput = io.Discard
	}
	if executor.dependencies.DisableWorkflowLogging {
		errorWriter = io.Discard
	}
	reporterOptions := []shared.ReporterOption{
		shared.WithRepositoryHeaders(executor.dependencies.HumanReadableLogging),
	}
	if len(executor.dependencies.ReporterOptions) > 0 {
		reporterOptions = append(reporterOptions, executor.dependencies.ReporterOptions...)
	}
	reporter := shared.NewStructuredReporter(
		reporterOutput,
		errorWriter,
		reporterOptions...,
	)
	environment := &Environment{
		AuditService:                   auditService,
		GitExecutor:                    executor.dependencies.GitExecutor,
		RepositoryManager:              executor.dependencies.RepositoryManager,
		GitHubClient:                   executor.dependencies.GitHubClient,
		GitHubMetadataResolver:         executor.dependencies.GitHubMetadataResolver,
		FileSystem:                     executor.dependencies.FileSystem,
		Prompter:                       dispatchingPrompter,
		PromptState:                    promptState,
		Output:                         executor.dependencies.Output,
		Errors:                         executor.dependencies.Errors,
		Reporter:                       reporter,
		Logger:                         executor.dependencies.Logger,
		Variables:                      NewVariableStore(),
		sharedState:                    &environmentSharedState{},
		suppressHeaders:                executor.dependencies.DisableHeaderDecoration,
		suppressOperationFailureOutput: executor.dependencies.SuppressOperationFailureOutput,
	}
	if localInspection {
		environment.AuditService = nil
	}
	environment.State = state
	if environment.Variables != nil {
		if runID, err := NewVariableName("workflow_run_id"); err == nil {
			environment.Variables.Seed(runID, time.Now().UTC().Format("20060102T150405"))
		}
	}
	if len(runtimeOptions.Variables) > 0 && environment.Variables != nil {
		for key, value := range runtimeOptions.Variables {
			environment.Variables.Seed(VariableName(key), value)
		}
	}

	discoveryDetails := map[string]string{
		"step":    workflowDiscoveryStepNameConstant,
		"outcome": workflowDiscoveryOutcomeConstant,
		"reason":  workflowDiscoveryReasonConstant,
	}
	for _, skippedPath := range skippedSubdirectories {
		reporter.Report(shared.Event{
			Level: shared.EventLevelWarn, Code: shared.EventCodeWorkflowStepSummary,
			RepositoryPath: skippedPath, Message: workflowDiscoveryMissingOwnerReason,
			Details: map[string]string{
				"step": workflowDiscoveryStepNameConstant, "outcome": workflowDiscoverySkippedOutcome,
				"reason": workflowDiscoveryMissingOwnerReason,
			},
		})
	}
	for _, repository := range repositoryStates {
		if repository == nil {
			continue
		}
		identifier := selectOwnerRepository(repository)
		if reporter != nil {
			reporter.RecordRepository(identifier, repository.Path)
		}
		environment.ReportRepositoryEvent(
			repository,
			shared.EventLevelInfo,
			shared.EventCodeWorkflowStepSummary,
			"",
			discoveryDetails,
		)
	}

	stages, planError := planOperationStages(executor.nodes)
	if planError != nil {
		return outcome, planError
	}

	stageResults := runOperationStages(
		executionContext,
		stages,
		environment,
		state,
		reporter,
		runtimeOptions.WorkflowParallelism,
	)
	stageFailures := stageResults.failures

	outcome.StageOutcomes = append(outcome.StageOutcomes, stageResults.stageOutcomes...)

	orderedOperationOutcomes := make([]OperationOutcome, 0, len(stageResults.operationOutcomes))
	for _, stage := range stageResults.stageOutcomes {
		for _, operationName := range stage.Operations {
			if result, exists := stageResults.operationOutcomes[operationName]; exists {
				orderedOperationOutcomes = append(orderedOperationOutcomes, result)
			}
		}
	}
	outcome.OperationOutcomes = orderedOperationOutcomes

	if reporter != nil {
		summaryData := reporter.SummaryData()
		outcome.ReporterSummaryData = summaryData
		if executor.dependencies.Logger != nil {
			executor.dependencies.Logger.Info("workflow_summary", zap.Any("summary", summaryData))
		}
	}

	outcome.EndTime = time.Now()
	outcome.Duration = outcome.EndTime.Sub(outcome.StartTime)

	distinctErrors := make([]error, 0, len(stageFailures))
	failuresExport := make([]OperationFailure, 0, len(stageFailures))
	for _, failure := range stageFailures {
		distinctErrors = append(distinctErrors, failure.err)
		failuresExport = append(failuresExport, OperationFailure{
			Name:    failure.name,
			Error:   failure.err,
			Message: failure.message,
		})
	}
	outcome.Failures = failuresExport
	if cancellationError := context.Cause(executionContext); cancellationError != nil {
		return outcome, cancellationError
	}
	if len(stageFailures) == 0 {
		return outcome, nil
	}

	failureMessages := make([]string, 0, len(stageFailures))
	for _, failure := range stageFailures {
		failureMessages = append(failureMessages, failure.message)
	}
	message := strings.Join(failureMessages, "\n")

	return outcome, operationFailureError{
		message: message,
		cause:   errors.Join(distinctErrors...),
	}
}

func (executor *Executor) discoverRepositoryStates(executionContext context.Context, roots []string, auditService *audit.Service, localInspection bool) ([]*RepositoryState, []string, error) {
	var inspections []audit.RepositoryInspection
	var inspectionError error
	if localInspection {
		var repositories []string
		repositories, inspectionError = executor.dependencies.RepositoryDiscoverer.DiscoverRepositories(roots)
		for _, path := range repositories {
			inspections = append(inspections, audit.RepositoryInspection{Path: path, FolderName: filepath.Base(path), IsGitRepository: true})
		}
	} else {
		inspections, inspectionError = auditService.DiscoverInspections(executionContext, roots, false, false, audit.InspectionDepthFull)
	}
	if inspectionError != nil {
		return nil, nil, inspectionError
	}

	repositoryStates := make([]*RepositoryState, 0, len(inspections))
	existingRepositories := make(map[string]struct{})
	worktreeInspections := make(map[string]*audit.RepositoryInspection, len(inspections))
	for inspectionIndex := range inspections {
		state := NewRepositoryState(inspections[inspectionIndex])
		state.PathDepth = repositoryPathDepth(state.Path)
		repositoryStates = append(repositoryStates, state)
		canonicalPath := canonicalRepositoryIdentifier(state.Path)
		existingRepositories[canonicalPath] = struct{}{}
		worktreeInspections[canonicalPath] = &inspections[inspectionIndex]
	}

	var skippedSubdirectories []string
	for _, sanitizedRoot := range roots {
		canonicalRoot := canonicalRepositoryIdentifier(sanitizedRoot)
		if _, alreadyPresent := existingRepositories[canonicalRoot]; alreadyPresent {
			continue
		}
		insideWorktree, isRoot, probeError := gitrepo.ProbeWorktree(executionContext, executor.dependencies.GitExecutor, sanitizedRoot)
		if probeError != nil || !insideWorktree {
			continue
		}
		if isRoot && !localInspection {
			// Metadata-backed worktree roots must come from audit inspection.
			continue
		}
		inspection := audit.RepositoryInspection{Path: sanitizedRoot, FolderName: filepath.Base(sanitizedRoot), IsGitRepository: true}
		if !localInspection {
			worktreeRoot, rootError := executor.containingWorktreeRoot(executionContext, sanitizedRoot, canonicalRoot)
			if rootError != nil {
				return nil, nil, rootError
			}
			ownerKey := canonicalRepositoryIdentifier(worktreeRoot)
			ownerInspection, inspected := worktreeInspections[ownerKey]
			if !inspected {
				ownerInspection, inspectionError = auditService.InspectWorktree(executionContext, worktreeRoot, audit.InspectionDepthFull)
				if inspectionError != nil {
					return nil, nil, inspectionError
				}
				worktreeInspections[ownerKey] = ownerInspection
			}
			if ownerInspection == nil || ownerInspection.FinalOwnerRepo == "" {
				skippedSubdirectories = append(skippedSubdirectories, sanitizedRoot)
				continue
			}
			inspection = *ownerInspection
			inspection.Path = sanitizedRoot
			inspection.FolderName = filepath.Base(sanitizedRoot)
		}
		state := NewRepositoryState(inspection)
		state.PathDepth = repositoryPathDepth(state.Path)
		repositoryStates = append(repositoryStates, state)
		existingRepositories[canonicalRoot] = struct{}{}
	}

	var includedPaths map[string]struct{}
	if localInspection {
		candidates := make([]string, len(repositoryStates))
		for index, repository := range repositoryStates {
			candidates[index] = repository.Path
		}
		included, filterError := shared.FilterIgnoredRepositories(executionContext, executor.dependencies.GitExecutor, candidates)
		if filterError != nil {
			return nil, nil, filterError
		}
		includedPaths = make(map[string]struct{}, len(included))
		for _, path := range included {
			includedPaths[path] = struct{}{}
		}
		repositoryStates = slices.DeleteFunc(repositoryStates, func(repository *RepositoryState) bool {
			_, include := includedPaths[repository.Path]
			return !include
		})
	}
	for _, inspection := range inspections {
		if localInspection {
			if _, include := includedPaths[inspection.Path]; !include {
				continue
			}
		}
		_, isRoot, probeError := gitrepo.ProbeWorktree(executionContext, executor.dependencies.GitExecutor, inspection.Path)
		if probeError == nil && !isRoot {
			probeError = errors.New("discovered path must be a Git worktree root")
		}
		if probeError != nil {
			return nil, nil, audit.InspectionError{Path: inspection.Path, Operation: "repository probe", Cause: probeError}
		}
	}

	return repositoryStates, skippedSubdirectories, nil
}

func (executor *Executor) loadExactRepositoryStates(ctx context.Context, paths []string, auditService *audit.Service, localInspection bool) ([]string, []*RepositoryState, error) {
	checkouts, err := gitrepo.ResolveWorktreeRoots(ctx, executor.dependencies.GitExecutor, paths)
	if err != nil {
		return nil, nil, err
	}

	roots := make([]string, 0, len(checkouts))
	states := make([]*RepositoryState, 0, len(checkouts))
	for _, checkout := range checkouts {
		path := checkout.RealPath
		inspection := audit.RepositoryInspection{Path: path, FolderName: filepath.Base(path), IsGitRepository: true}
		if !localInspection {
			inspection, err = inspectExactWorktree(ctx, auditService, path)
			if err != nil {
				return nil, nil, err
			}
		}
		state := NewRepositoryState(inspection)
		state.PathDepth = repositoryPathDepth(path)
		state.exactWorktreeGit = executor.dependencies.GitExecutor
		roots = append(roots, path)
		states = append(states, state)
	}
	return roots, states, nil
}

func (executor *Executor) containingWorktreeRoot(ctx context.Context, selectedPath string, canonicalSelection string) (string, error) {
	result, err := executor.dependencies.GitExecutor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{"rev-parse", "--show-toplevel"},
		WorkingDirectory: selectedPath,
	})
	if err != nil {
		return "", audit.InspectionError{Path: selectedPath, Operation: "worktree root", Cause: err}
	}
	root, terminated := strings.CutSuffix(result.StandardOutput, "\n")
	if runtime.GOOS == "windows" {
		root = strings.TrimSuffix(root, "\r")
	}
	if !terminated || !filepath.IsAbs(root) {
		return "", audit.InspectionError{Path: selectedPath, Operation: "worktree root", Cause: errors.New("expected an absolute worktree root from Git")}
	}
	canonicalRoot := canonicalRepositoryIdentifier(root)
	relativeSelection, relativeError := filepath.Rel(canonicalRoot, canonicalSelection)
	if relativeError != nil || relativeSelection == "." || !filepath.IsLocal(relativeSelection) {
		return "", audit.InspectionError{Path: selectedPath, Operation: "worktree root", Cause: fmt.Errorf("selection must be inside the worktree %q", root)}
	}
	return root, nil
}

func canonicalRepositoryIdentifier(path string) string {
	cleaned := filepath.Clean(path)

	absolutePath := cleaned
	if abs, err := filepath.Abs(cleaned); err == nil {
		absolutePath = filepath.Clean(abs)
	}

	resolvedPath := absolutePath
	if evaluated, err := filepath.EvalSymlinks(absolutePath); err == nil && len(strings.TrimSpace(evaluated)) > 0 {
		resolvedPath = filepath.Clean(evaluated)
	}

	if runtime.GOOS == "windows" {
		resolvedPath = strings.ToLower(resolvedPath)
	}

	return resolvedPath
}

func repositoryPathDepth(path string) int {
	cleaned := filepath.Clean(path)
	if len(cleaned) == 0 || cleaned == "." {
		return 0
	}
	normalized := filepath.ToSlash(cleaned)
	return strings.Count(normalized, "/")
}

func markNestedRepositoryAncestors(repositories []*RepositoryState) {
	for ancestorIndex := range repositories {
		ancestorPath := repositories[ancestorIndex].Path
		for candidateIndex := range repositories {
			if ancestorIndex == candidateIndex {
				continue
			}
			descendantPath := repositories[candidateIndex].Path
			if isAncestorPath(ancestorPath, descendantPath) {
				repositories[ancestorIndex].HasNestedRepositories = true
				break
			}
		}
	}
}

func isAncestorPath(potentialAncestor string, potentialDescendant string) bool {
	if len(strings.TrimSpace(potentialAncestor)) == 0 || len(strings.TrimSpace(potentialDescendant)) == 0 {
		return false
	}
	relativePath, relativeError := filepath.Rel(potentialAncestor, potentialDescendant)
	if relativeError != nil {
		return false
	}
	if relativePath == "." {
		return false
	}
	return !strings.HasPrefix(relativePath, "..")
}

func captureInitialCleanStatuses(executionContext context.Context, manager shared.GitRepositoryManager, repositories []*RepositoryState) {
	if manager == nil {
		return
	}
	for repositoryIndex := range repositories {
		repository := repositories[repositoryIndex]
		clean, cleanError := manager.CheckCleanWorktree(executionContext, repository.Path)
		if cleanError != nil {
			continue
		}
		repository.InitialCleanWorktree = clean
	}
}

func formatOperationFailure(environment *Environment, err error, operationName string) string {
	var operationError repoerrors.OperationError
	if errors.As(err, &operationError) {
		formatted := formatRepositoryOperationError(environment, operationError)
		return strings.TrimSuffix(formatted, "\n")
	}

	message := strings.TrimSpace(err.Error())
	if len(message) == 0 {
		if len(operationName) == 0 {
			return "operation failed"
		}
		return fmt.Sprintf("%s failed", operationName)
	}
	if len(operationName) == 0 {
		return message
	}

	if strings.EqualFold(strings.TrimSpace(operationName), commandTasksApplyKey) {
		return message
	}

	lowerMessage := strings.ToLower(message)
	lowerOperation := strings.ToLower(operationName)
	if strings.HasPrefix(lowerMessage, lowerOperation) {
		return message
	}

	return fmt.Sprintf("%s: %s", operationName, message)
}
