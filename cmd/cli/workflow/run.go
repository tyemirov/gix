package workflow

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tyemirov/gix/internal/llmclient"
	"github.com/tyemirov/gix/internal/repos/shared"
	"github.com/tyemirov/gix/internal/utils"
	flagutils "github.com/tyemirov/gix/internal/utils/flags"
	rootutils "github.com/tyemirov/gix/internal/utils/roots"
	"github.com/tyemirov/gix/internal/workflow"
	"github.com/tyemirov/gix/pkg/taskrunner"
)

const (
	commandUseConstant              = "workflow [file|preset]"
	commandShortDescriptionConstant = "Run a configured workflow, YAML or JSON file, or embedded preset"
	commandLongDescriptionConstant  = `Run the workflow defined in config.yml, a YAML or JSON file, or an embedded preset.
Use --list-presets to display the available preset names. Preset discovery requires a valid gix config.`
	commandExampleConstant = `  gix workflow
  gix workflow --list-presets
  gix workflow ./workflow.yaml --roots ~/Development
  gix workflow license --roots ~/Development`
	requireCleanFlagNameConstant                = "require-clean"
	requireCleanFlagDescriptionConstant         = "Require clean worktrees for rename operations"
	variableFlagNameConstant                    = "var"
	variableFlagDescriptionConstant             = "Set workflow variable (key=value). Repeatable."
	variableFileFlagNameConstant                = "var-file"
	variableFileFlagDescriptionConstant         = "Load workflow variables from a YAML/JSON file. Repeatable."
	workflowWorkersFlagNameConstant             = "workflow-workers"
	workflowWorkersFlagDescriptionConstant      = "Maximum number of repositories to process concurrently"
	listPresetsFlagNameConstant                 = "list-presets"
	listPresetsFlagDescriptionConstant          = "List embedded workflow presets and exit"
	configurationPathRequiredMessageConstant    = "define a workflow in config.yml or provide a workflow file or preset name"
	loadConfigurationErrorTemplateConstant      = "unable to load workflow configuration: %w"
	loadPresetErrorTemplateConstant             = "unable to load embedded workflow %q: %w"
	buildOperationsErrorTemplateConstant        = "unable to build workflow operations: %w"
	workflowConfigurationMissingMessageConstant = "workflow configuration must define at least one step"
)

// CommandBuilder assembles the workflow command.
type CommandBuilder struct {
	LoggerProvider               LoggerProvider
	Discoverer                   shared.RepositoryDiscoverer
	GitExecutor                  shared.GitExecutor
	FileSystem                   shared.FileSystem
	PrompterFactory              PrompterFactory
	HumanReadableLoggingProvider func() bool
	ConfigurationProvider        func() CommandConfiguration
	OperationExecutorFactory     OperationExecutorFactory
	PresetCatalogFactory         func() PresetCatalog
}

// Build constructs the workflow command.
func (builder *CommandBuilder) Build() (*cobra.Command, error) {
	command := &cobra.Command{
		Use:     commandUseConstant,
		Short:   commandShortDescriptionConstant,
		Long:    commandLongDescriptionConstant,
		Example: commandExampleConstant,
		RunE:    builder.run,
	}

	flagutils.AddToggleFlag(command.Flags(), nil, requireCleanFlagNameConstant, "", false, requireCleanFlagDescriptionConstant)
	flagutils.AddToggleFlag(command.Flags(), nil, listPresetsFlagNameConstant, "", false, listPresetsFlagDescriptionConstant)
	command.Flags().StringArray(variableFlagNameConstant, nil, variableFlagDescriptionConstant)
	command.Flags().StringArray(variableFileFlagNameConstant, nil, variableFileFlagDescriptionConstant)
	command.Flags().Int(workflowWorkersFlagNameConstant, 1, workflowWorkersFlagDescriptionConstant)

	return command, nil
}

func (builder *CommandBuilder) run(command *cobra.Command, arguments []string) error {
	executionFlags, executionFlagsAvailable := flagutils.ResolveExecutionFlags(command)
	contextAccessor := utils.NewCommandContextAccessor()
	presetCatalog := builder.resolvePresetCatalog()
	commandConfiguration := builder.resolveConfiguration()
	listPresets := false
	if command != nil {
		listFlagValue, _, listFlagError := flagutils.BoolFlag(command, listPresetsFlagNameConstant)
		if listFlagError != nil && !errors.Is(listFlagError, flagutils.ErrFlagNotDefined) {
			return listFlagError
		}
		listPresets = listFlagValue
	}
	if listPresets {
		builder.printPresetList(command, presetCatalog)
		return nil
	}

	configurationPathCandidate := ""
	remainingArguments := []string{}
	if len(arguments) > 0 {
		configurationPathCandidate = strings.TrimSpace(arguments[0])
		if len(arguments) > 1 {
			remainingArguments = append(remainingArguments, arguments[1:]...)
		}
	} else if commandConfiguration.ConfiguredWorkflow == nil {
		configurationPathFromContext, configurationPathAvailable := contextAccessor.ConfigurationFilePath(command.Context())
		if configurationPathAvailable {
			configurationPathCandidate = strings.TrimSpace(configurationPathFromContext)
		}
	}

	configuredWorkflowSelected := len(arguments) == 0 && commandConfiguration.ConfiguredWorkflow != nil
	if !configuredWorkflowSelected && len(configurationPathCandidate) == 0 {
		if helpError := displayCommandHelp(command); helpError != nil {
			return helpError
		}
		return errors.New(configurationPathRequiredMessageConstant)
	}

	var workflowConfiguration workflow.Configuration
	if configuredWorkflowSelected {
		workflowConfiguration = cloneConfiguredWorkflow(*commandConfiguration.ConfiguredWorkflow)
		if len(workflowConfiguration.Steps) == 0 {
			return errors.New(workflowConfigurationMissingMessageConstant)
		}
	} else {
		configurationPath := configurationPathCandidate
		loadedFromPreset := false
		presetConfiguration, presetFound, presetError := presetCatalog.Load(configurationPath)
		if presetError != nil {
			return fmt.Errorf(loadPresetErrorTemplateConstant, configurationPath, presetError)
		}
		if presetFound {
			workflowConfiguration = presetConfiguration
			loadedFromPreset = true
		}

		if !loadedFromPreset {
			loadedConfiguration, configurationError := workflow.LoadConfiguration(configurationPath)
			if configurationError != nil {
				return fmt.Errorf(loadConfigurationErrorTemplateConstant, configurationError)
			}
			workflowConfiguration = loadedConfiguration
		}
	}

	variableAssignments, variableError := builder.resolveVariables(command, commandConfiguration)
	if variableError != nil {
		return variableError
	}

	if overrideError := applyVariableOverrides(&workflowConfiguration, variableAssignments); overrideError != nil {
		return overrideError
	}

	nodes, operationsError := workflow.BuildOperations(workflowConfiguration)
	if operationsError != nil {
		return fmt.Errorf(buildOperationsErrorTemplateConstant, operationsError)
	}

	requireCleanDefault := commandConfiguration.RequireClean
	if command != nil {
		requireCleanFlagValue, requireCleanFlagChanged, requireCleanFlagError := flagutils.BoolFlag(command, requireCleanFlagNameConstant)
		if requireCleanFlagError != nil && !errors.Is(requireCleanFlagError, flagutils.ErrFlagNotDefined) {
			return requireCleanFlagError
		}
		if requireCleanFlagChanged {
			requireCleanDefault = requireCleanFlagValue
		}
	}

	workflow.ApplyDefaults(nodes, workflow.OperationDefaults{RequireClean: requireCleanDefault})
	runtimeRequirements := deriveRuntimeRequirements(nodes)

	dependencyOptions := taskrunner.DependenciesOptions{Command: command}
	if command != nil {
		dependencyOptions.Output = utils.NewFlushingWriter(command.OutOrStdout())
		dependencyOptions.Errors = utils.NewFlushingWriter(command.ErrOrStderr())
	}
	workflow.ApplyLLMConnections(nodes, commandConfiguration.ConnectionProfiles, llmclient.NewConnectionSession(dependencyOptions.Errors))
	dependencyOptions.EventFormatter = workflow.NewWorkflowYAMLFormatter()

	dependencyResult, dependencyError := taskrunner.BuildDependencies(
		taskrunner.DependenciesConfig{
			LoggerProvider:               builder.LoggerProvider,
			HumanReadableLoggingProvider: builder.HumanReadableLoggingProvider,
			RepositoryDiscoverer:         builder.Discoverer,
			GitExecutor:                  builder.GitExecutor,
			FileSystem:                   builder.FileSystem,
			PrompterFactory:              builder.PrompterFactory,
		},
		dependencyOptions,
	)
	if dependencyError != nil {
		return dependencyError
	}

	workflowDependencies := dependencyResult.Workflow
	roots, rootsError := rootutils.Resolve(command, remainingArguments, commandConfiguration.Roots)
	if rootsError != nil {
		return rootsError
	}

	assumeYes := commandConfiguration.AssumeYes
	if executionFlagsAvailable && executionFlags.AssumeYesSet {
		assumeYes = executionFlags.AssumeYes
	}

	workflowWorkers := commandConfiguration.WorkflowWorkers
	if command != nil {
		workerValue, workerErr := command.Flags().GetInt(workflowWorkersFlagNameConstant)
		if workerErr != nil {
			return workerErr
		}
		if command.Flags().Changed(workflowWorkersFlagNameConstant) {
			workflowWorkers = workerValue
		}
	}

	runtimeOptions := workflow.RuntimeOptions{
		AssumeYes:                            assumeYes,
		IncludeNestedRepositories:            runtimeRequirements.includeNestedRepositories,
		ProcessRepositoriesByDescendingDepth: runtimeRequirements.processRepositoriesByDescendingDepth,
		CaptureInitialWorktreeStatus:         runtimeRequirements.captureInitialWorktreeStatus,
		WorkflowParallelism:                  workflowWorkers,
		Variables:                            variableAssignments,
	}

	executor := ResolveOperationExecutor(builder.OperationExecutorFactory, nodes, workflowDependencies)
	outcome, runErr := executor.Execute(command.Context(), roots, runtimeOptions)
	summary := taskrunner.RenderSummaryLine(outcome.ReporterSummaryData, roots)
	if len(strings.TrimSpace(summary)) > 0 {
		if workflowDependencies.Errors != nil {
			fmt.Fprintln(workflowDependencies.Errors, summary)
		} else if workflowDependencies.Output != nil {
			fmt.Fprintln(workflowDependencies.Output, summary)
		}
	}
	return runErr
}

func (builder *CommandBuilder) resolveConfiguration() CommandConfiguration {
	if builder.ConfigurationProvider == nil {
		return DefaultCommandConfiguration()
	}

	provided := builder.ConfigurationProvider()
	return provided.Sanitize()
}

func (builder *CommandBuilder) resolveVariables(command *cobra.Command, configuration CommandConfiguration) (map[string]string, error) {
	variableAssignments := make(map[string]string)
	if len(configuration.Variables) > 0 {
		for key, value := range configuration.Variables {
			normalizedKey, normalizeError := normalizeVariableName(key)
			if normalizeError != nil {
				return nil, fmt.Errorf("invalid workflow variable %q in configuration: %w", key, normalizeError)
			}
			variableAssignments[normalizedKey] = value
		}
	}

	if command != nil {
		varFiles, varFileError := command.Flags().GetStringArray(variableFileFlagNameConstant)
		if varFileError != nil {
			return nil, varFileError
		}
		fileVariables, loadError := loadVariablesFromFiles(varFiles)
		if loadError != nil {
			return nil, loadError
		}
		for key, value := range fileVariables {
			variableAssignments[key] = value
		}

		varAssignments, varError := command.Flags().GetStringArray(variableFlagNameConstant)
		if varError != nil {
			return nil, varError
		}
		parsedAssignments, parseError := parseVariableAssignments(varAssignments)
		if parseError != nil {
			return nil, parseError
		}
		for key, value := range parsedAssignments {
			variableAssignments[key] = value
		}
	}

	if len(variableAssignments) == 0 {
		return nil, nil
	}
	return variableAssignments, nil
}

func applyVariableOverrides(configuration *workflow.Configuration, variables map[string]string) error {
	if configuration == nil || len(variables) == 0 {
		return nil
	}

	ownerValue := strings.TrimSpace(variables["owner"])
	fromProtocol := strings.TrimSpace(variables["from"])
	toProtocol := strings.TrimSpace(variables["to"])
	historyPaths := parseWorkflowPathsVariable(variables["paths"])
	historyRemote := strings.TrimSpace(variables["remote"])
	historyPush, historyPushProvided := parseWorkflowBooleanVariable(variables["push"])
	historyRestore, historyRestoreProvided := parseWorkflowBooleanVariable(variables["restore"])
	historyPushMissing, historyPushMissingProvided := parseWorkflowBooleanVariable(variables["push_missing"])
	historyVariablesProvided := len(historyPaths) > 0 || len(historyRemote) > 0 || historyPushProvided || historyRestoreProvided || historyPushMissingProvided

	for stepIndex := range configuration.Steps {
		commandKey := workflow.CommandPathKey(configuration.Steps[stepIndex].Command)
		switch commandKey {
		case "remote update-to-canonical":
			if len(ownerValue) == 0 {
				continue
			}
			if configuration.Steps[stepIndex].Options == nil {
				configuration.Steps[stepIndex].Options = make(map[string]any)
			}
			configuration.Steps[stepIndex].Options["owner"] = ownerValue
		case "remote update-protocol":
			if len(fromProtocol) == 0 && len(toProtocol) == 0 {
				continue
			}
			if configuration.Steps[stepIndex].Options == nil {
				configuration.Steps[stepIndex].Options = make(map[string]any)
			}
			if len(fromProtocol) > 0 {
				configuration.Steps[stepIndex].Options["from"] = fromProtocol
			}
			if len(toProtocol) > 0 {
				configuration.Steps[stepIndex].Options["to"] = toProtocol
			}
		case "tasks apply":
			if !historyVariablesProvided {
				continue
			}

			updatedOptions, _, historyOverrideError := workflow.ApplyHistoryPurgeActionOverrides(
				configuration.Steps[stepIndex].Options,
				workflow.HistoryPurgeActionOverrides{
					Paths:       historyPaths,
					RemoteName:  historyRemote,
					Push:        workflowBooleanOverride(historyPush, historyPushProvided),
					Restore:     workflowBooleanOverride(historyRestore, historyRestoreProvided),
					PushMissing: workflowBooleanOverride(historyPushMissing, historyPushMissingProvided),
				},
			)
			if historyOverrideError != nil {
				return historyOverrideError
			}
			configuration.Steps[stepIndex].Options = updatedOptions
		}
	}

	if licenseOverrideError := applyLicenseTemplateOverrides(configuration, variables); licenseOverrideError != nil {
		return licenseOverrideError
	}
	return nil
}

func parseWorkflowPathsVariable(rawValue string) []string {
	trimmed := strings.TrimSpace(rawValue)
	if len(trimmed) == 0 {
		return nil
	}
	segments := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == ',' || r == '\n' || r == ';'
	})
	paths := make([]string, 0, len(segments))
	for _, entry := range segments {
		normalized := strings.TrimSpace(entry)
		if len(normalized) == 0 {
			continue
		}
		paths = append(paths, normalized)
	}
	return paths
}

func parseWorkflowBooleanVariable(rawValue string) (bool, bool) {
	trimmed := strings.TrimSpace(rawValue)
	if len(trimmed) == 0 {
		return false, false
	}
	parsed, err := strconv.ParseBool(trimmed)
	if err != nil {
		return false, false
	}
	return parsed, true
}

func workflowBooleanOverride(value bool, provided bool) *bool {
	if !provided {
		return nil
	}
	return &value
}

func (builder *CommandBuilder) resolvePresetCatalog() PresetCatalog {
	if builder.PresetCatalogFactory != nil {
		if catalog := builder.PresetCatalogFactory(); catalog != nil {
			return catalog
		}
	}
	return NewEmbeddedPresetCatalog()
}

func (builder *CommandBuilder) printPresetList(command *cobra.Command, catalog PresetCatalog) {
	output := utils.NewFlushingWriter(command.OutOrStdout())
	if catalog == nil {
		fmt.Fprintln(output, "No embedded workflows available.")
		return
	}

	presets := catalog.List()
	if len(presets) == 0 {
		fmt.Fprintln(output, "No embedded workflows available.")
		return
	}

	fmt.Fprintln(output, "Embedded workflows:")
	for _, preset := range presets {
		description := strings.TrimSpace(preset.Description)
		if len(description) == 0 {
			fmt.Fprintf(output, "  - %s\n", preset.Name)
			continue
		}
		fmt.Fprintf(output, "  - %s: %s\n", preset.Name, description)
	}
}
