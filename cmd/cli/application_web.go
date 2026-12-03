package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"go.uber.org/zap"

	changelogcmd "github.com/tyemirov/gix/cmd/cli/changelog"
	commitcmd "github.com/tyemirov/gix/cmd/cli/commit"
	"github.com/tyemirov/gix/internal/audit"
	"github.com/tyemirov/gix/internal/branches/syncflow"
	internalchangelog "github.com/tyemirov/gix/internal/changelog"
	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/gitrepo"
	"github.com/tyemirov/gix/internal/llmclient"
	reposdeps "github.com/tyemirov/gix/internal/repos/dependencies"
	"github.com/tyemirov/gix/internal/repos/shared"
	flagutils "github.com/tyemirov/gix/internal/utils/flags"
	rootutils "github.com/tyemirov/gix/internal/utils/roots"
	"github.com/tyemirov/gix/internal/web"
	"github.com/tyemirov/gix/internal/workflow"
	"github.com/tyemirov/gix/pkg/taskrunner"
	"github.com/tyemirov/utils/llm"
)

const (
	webLaunchModeCurrentRepositoryConstant      = "current_repo"
	webLaunchModeConfiguredRootsConstant        = "configured_roots"
	webLaunchModeDiscoveredRepositoriesConstant = "discovered_repositories"
	webNoRepositoriesErrorTemplateConstant      = "no Git repositories found beneath %s"
	webRepositoryIDTemplateConstant             = "repo-%03d"
	webDynamicRepositoryIDTemplateConstant      = "repo-path-%016x"
	webRepositoryPathRequiredErrorConstant      = "repository path is required"
	gitRevParseSubcommandConstant               = "rev-parse"
	gitShowTopLevelArgumentConstant             = "--show-toplevel"
	gitSymbolicRefSubcommandConstant            = "symbolic-ref"
	gitSymbolicRefQuietArgumentConstant         = "--quiet"
	gitShortArgumentConstant                    = "--short"
	gitHeadReferenceConstant                    = "HEAD"
	gitOriginHeadReferenceConstant              = "refs/remotes/origin/HEAD"
	gitOriginPrefixConstant                     = "origin/"
	webAuditChangeDeleteRejectedConstant        = "delete_folder requires confirm_delete"
	webAuditChangeDeleteRootRejectedConstant    = "delete_folder does not allow deleting filesystem roots"
	webAuditChangeProtocolMissingConstant       = "convert_protocol requires source_protocol and target_protocol"
	webAuditChangeSyncStrategyTemplateConstant  = "unsupported sync strategy %q"
	webAuditChangeKindTemplateConstant          = "unsupported audit change kind %q"
	webAuditChangeChangelogBranchRejected       = "update_changelog requires the current branch to match the default branch"
	webAuditChangeChangelogTaggedRejected       = "update_changelog requires HEAD to be untagged"
	webAuditChangeCommitMessageTemplateConstant = "Generated commit message:\n%s\n"
	webAuditChangeUpdatedFileTemplateConstant   = "UPDATED: %s\n"
	webAuditChangelogFileNameConstant           = "CHANGELOG.md"
	webAuditDefaultReleaseVersionConstant       = "v0.1.0"
	webAuditGitDescribeSubcommandConstant       = "describe"
	webAuditGitDescribeTagsArgumentConstant     = "--tags"
	webAuditGitDescribeAbbrevArgumentConstant   = "--abbrev=0"
	webAuditGitTagSubcommandConstant            = "tag"
	webAuditGitPointsAtArgumentConstant         = "--points-at"
	webAuditChangeStatusSucceededConstant       = "succeeded"
	webAuditChangeStatusSkippedConstant         = "skipped"
	webAuditChangeStatusFailedConstant          = "failed"
)

var webReleaseVersionPattern = regexp.MustCompile(`^(v?)(\d+)\.(\d+)\.(\d+)(?:-rc(\d+))?$`)

type webRunner func(context.Context, web.ServerOptions) error

type execshellGitExecutor = shared.GitExecutor
type webGitRepositoryManager = shared.GitRepositoryManager
type webGitHubMetadataResolver = shared.GitHubMetadataResolver

type webLaunchConfiguration struct {
	bind string
	port int
}

func newWebLaunchConfiguration(rawPortValue string, rawBindValue string, bindProvided bool) (webLaunchConfiguration, error) {
	portValue, portError := parseWebLaunchPort(rawPortValue)
	if portError != nil {
		return webLaunchConfiguration{}, portError
	}

	bindValue, bindError := parseWebLaunchBind(rawBindValue, bindProvided)
	if bindError != nil {
		return webLaunchConfiguration{}, bindError
	}

	return webLaunchConfiguration{
		bind: bindValue,
		port: portValue,
	}, nil
}

func parseWebLaunchPort(rawValue string) (int, error) {
	trimmedValue := strings.TrimSpace(rawValue)
	if len(trimmedValue) == 0 {
		trimmedValue = webDefaultPortConstant
	}

	portValue, parseError := strconv.Atoi(trimmedValue)
	if parseError != nil {
		return 0, fmt.Errorf(webPortInvalidTemplateConstant, rawValue)
	}
	if portValue < 1 || portValue > 65535 {
		return 0, fmt.Errorf(webPortRangeTemplateConstant, portValue)
	}

	return portValue, nil
}

func parseWebLaunchBind(rawValue string, bindProvided bool) (string, error) {
	if !bindProvided {
		return webListenHostConstant, nil
	}

	trimmedValue := strings.TrimSpace(rawValue)
	if len(trimmedValue) == 0 {
		return "", errors.New(webBindRequiredConstant)
	}

	return trimmedValue, nil
}

func (configuration webLaunchConfiguration) listenAddress() string {
	return net.JoinHostPort(configuration.bind, strconv.Itoa(configuration.port))
}

func (configuration webLaunchConfiguration) launchURL() string {
	return (&url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort(configuration.bind, strconv.Itoa(configuration.port)),
	}).String()
}

func (application *Application) handleWebLaunch(command *cobra.Command, arguments []string) (bool, error) {
	launchConfiguration, requested, configurationError := application.resolveWebLaunchConfiguration(command, arguments)
	if configurationError != nil {
		return true, configurationError
	}
	if !requested {
		return false, nil
	}

	outputWriter := io.Writer(nil)
	executionContext := context.Background()
	if command != nil {
		outputWriter = command.OutOrStdout()
		executionContext = command.Context()
	}
	if executionContext == nil {
		executionContext = context.Background()
	}
	if outputWriter != nil {
		if _, writeError := fmt.Fprintf(outputWriter, webLaunchMessageTemplateConstant, launchConfiguration.launchURL()); writeError != nil {
			return true, writeError
		}
	}

	launchRoots, launchRootsError := resolveWebLaunchRoots(command)
	if launchRootsError != nil {
		return true, launchRootsError
	}

	repositoryCatalog := application.repositoryCatalog(executionContext, launchRoots)

	return true, application.webRunner(executionContext, web.ServerOptions{
		Address:           launchConfiguration.listenAddress(),
		Repositories:      repositoryCatalog,
		BrowseDirectories: application.newWebDirectoryBrowser(),
		InspectAudit:      application.newWebAuditInspector(),
		ApplyAuditChanges: application.newWebAuditChangeExecutor(),
	})
}

func (application *Application) resolveWebLaunchConfiguration(command *cobra.Command, arguments []string) (webLaunchConfiguration, bool, error) {
	if command == nil {
		return webLaunchConfiguration{}, false, nil
	}

	webEnabled, _, flagError := flagutils.BoolFlag(command, webFlagNameConstant)
	switch {
	case flagError == nil:
	case errors.Is(flagError, flagutils.ErrFlagNotDefined):
		return webLaunchConfiguration{}, false, nil
	default:
		return webLaunchConfiguration{}, false, flagError
	}

	rawBindValue, bindChanged, bindFlagError := flagutils.StringFlag(command, webBindFlagNameConstant)
	switch {
	case bindFlagError == nil:
	case errors.Is(bindFlagError, flagutils.ErrFlagNotDefined):
		rawBindValue = ""
		bindChanged = false
	default:
		return webLaunchConfiguration{}, false, bindFlagError
	}

	rawPortValue, portChanged, portFlagError := flagutils.StringFlag(command, webPortFlagNameConstant)
	switch {
	case portFlagError == nil:
	case errors.Is(portFlagError, flagutils.ErrFlagNotDefined):
		rawPortValue = ""
		portChanged = false
	default:
		return webLaunchConfiguration{}, false, portFlagError
	}

	if !webEnabled && !bindChanged && !portChanged {
		return webLaunchConfiguration{}, false, nil
	}

	if !webEnabled && (bindChanged || portChanged) {
		return webLaunchConfiguration{}, true, errors.New(webNetworkFlagsRequireWebConstant)
	}

	if webEnabled && len(arguments) > 0 {
		return webLaunchConfiguration{}, true, errors.New(webPositionalArgumentsRequirePortFlagConstant)
	}

	launchConfiguration, configurationError := newWebLaunchConfiguration(rawPortValue, rawBindValue, bindChanged)
	if configurationError != nil {
		return webLaunchConfiguration{}, true, configurationError
	}
	return launchConfiguration, true, nil
}

func resolveWebLaunchRoots(command *cobra.Command) ([]string, error) {
	if command == nil {
		return nil, nil
	}

	return rootutils.FlagValues(command)
}

func (application *Application) launchWebInterface(executionContext context.Context, options web.ServerOptions) error {
	return web.Run(executionContext, options)
}

func (application *Application) newWebDirectoryBrowser() web.DirectoryBrowser {
	repositoryDiscoverer := reposdeps.ResolveRepositoryDiscoverer(nil)
	gitExecutor, repositoryManager, dependencyError := application.webGitDependencies()

	return func(executionContext context.Context, path string) web.DirectoryListing {
		normalizedPath := canonicalWebPath(path)
		if len(normalizedPath) == 0 {
			return web.DirectoryListing{Error: webRepositoryPathRequiredErrorConstant}
		}

		discoveredRepositories, discoverError := repositoryDiscoverer.DiscoverRepositories([]string{normalizedPath})
		if discoverError != nil {
			return web.DirectoryListing{Path: normalizedPath, Error: discoverError.Error()}
		}

		folderIndex := make(map[string]int, len(discoveredRepositories))
		folders := make([]web.FolderDescriptor, 0, len(discoveredRepositories))
		for _, repositoryPath := range discoveredRepositories {
			normalizedRepositoryPath := canonicalWebPath(repositoryPath)
			if normalizedRepositoryPath == normalizedPath {
				continue
			}

			relativeRepositoryPath, relativePathError := filepath.Rel(normalizedPath, normalizedRepositoryPath)
			if relativePathError != nil || !relativeWebPathWithinBase(relativeRepositoryPath) || relativeRepositoryPath == "." {
				continue
			}

			relativeSegments := strings.Split(filepath.ToSlash(relativeRepositoryPath), "/")
			immediateChildName := relativeSegments[0]
			if len(immediateChildName) == 0 || immediateChildName == "." {
				continue
			}

			immediateChildPath := canonicalWebPath(filepath.Join(normalizedPath, immediateChildName))
			folderPosition, folderExists := folderIndex[immediateChildPath]
			if !folderExists {
				folderIndex[immediateChildPath] = len(folders)
				folders = append(folders, web.FolderDescriptor{
					Name: immediateChildName,
					Path: immediateChildPath,
				})
				folderPosition = len(folders) - 1
			}

			if len(relativeSegments) != 1 || normalizedRepositoryPath != immediateChildPath {
				continue
			}

			repositoryDescriptor := newDynamicWebRepositoryDescriptor(immediateChildPath)
			if dependencyError != nil {
				repositoryDescriptor.Error = dependencyError.Error()
			} else {
				repositoryDescriptor = application.inspectDynamicRepository(
					executionContext,
					immediateChildPath,
					gitExecutor,
					repositoryManager,
				)
			}

			folders[folderPosition].Repository = &repositoryDescriptor
		}

		sort.SliceStable(folders, func(first int, second int) bool {
			return folders[first].Name < folders[second].Name
		})

		return web.DirectoryListing{
			Path:    normalizedPath,
			Folders: folders,
		}
	}
}

func (application *Application) newWebAuditInspector() web.AuditInspector {
	return func(executionContext context.Context, request web.AuditInspectionRequest) web.AuditInspectionResponse {
		discoverer, gitExecutor, repositoryManager, githubResolver, dependencyError := application.webAuditDependencies()
		if dependencyError != nil {
			return web.AuditInspectionResponse{Error: dependencyError.Error()}
		}

		auditService := audit.NewService(
			discoverer,
			repositoryManager,
			gitExecutor,
			githubResolver,
			io.Discard,
			io.Discard,
		)

		inspections, inspectionError := auditService.DiscoverInspections(
			executionContext,
			append([]string(nil), request.Roots...),
			request.IncludeAll,
			false,
			audit.InspectionDepthFull,
		)
		if inspectionError != nil {
			return web.AuditInspectionResponse{Roots: append([]string(nil), request.Roots...), Error: inspectionError.Error()}
		}

		rows := make([]web.AuditInspectionRow, 0, len(inspections))
		for inspectionIndex := range inspections {
			rows = append(rows, mapAuditInspectionRow(inspections[inspectionIndex]))
		}

		return web.AuditInspectionResponse{
			Roots: append([]string(nil), request.Roots...),
			Rows:  rows,
		}
	}
}

func (application *Application) newWebAuditChangeExecutor() web.AuditChangeExecutor {
	return func(executionContext context.Context, request web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
		normalized, validationError := web.ValidateAuditChangeRequest(request)
		if validationError != nil {
			return web.AuditChangeApplyResponse{Error: validationError.Error()}
		}
		changes := normalized.Changes
		slices.SortStableFunc(changes, func(left web.AuditQueuedChange, right web.AuditQueuedChange) int {
			return cmpWebAuditChangePriority(left.Kind, right.Kind)
		})

		results := make([]web.AuditChangeApplyResult, 0, len(changes))
		for _, change := range changes {
			if cancellationError := executionContext.Err(); cancellationError != nil {
				results = append(results, web.AuditChangeApplyResult{ID: change.ID, Kind: change.Kind, Path: change.Path, Status: webAuditChangeStatusSkippedConstant, Error: cancellationError.Error()})
				continue
			}
			results = append(results, application.applyWebAuditChange(executionContext, change))
		}

		return web.AuditChangeApplyResponse{Results: results}
	}
}

func (application *Application) applyWebAuditChange(executionContext context.Context, change web.AuditQueuedChange) web.AuditChangeApplyResult {
	normalizedPath := change.Path
	result := web.AuditChangeApplyResult{
		ID:   change.ID,
		Kind: change.Kind,
		Path: normalizedPath,
	}

	outputBuffer := &bytes.Buffer{}
	errorBuffer := &bytes.Buffer{}

	applyError := error(nil)
	executionOutcome := workflow.ExecutionOutcome{}
	message := ""

	switch change.Kind {
	case web.AuditChangeKindDeleteFolder:
		if executionContext.Err() != nil {
			applyError = executionContext.Err()
			break
		}
		if !change.ConfirmDelete {
			applyError = errors.New(webAuditChangeDeleteRejectedConstant)
			break
		}
		if filepath.Dir(normalizedPath) == normalizedPath {
			applyError = errors.New(webAuditChangeDeleteRootRejectedConstant)
			break
		}
		if deleteError := os.RemoveAll(normalizedPath); deleteError != nil {
			applyError = deleteError
			break
		}
		_, _ = fmt.Fprintf(outputBuffer, "DELETED: %s\n", normalizedPath)
	case web.AuditChangeKindUpdateChangelog, web.AuditChangeKindCommitChanges:
		dependencies, dependencyError := application.webTaskRunnerDependencies(outputBuffer, errorBuffer)
		if dependencyError != nil {
			applyError = dependencyError
			break
		}

		switch change.Kind {
		case web.AuditChangeKindUpdateChangelog:
			applyError = application.applyWebAuditUpdateChangelog(
				executionContext,
				dependencies.GitExecutor,
				dependencies.FileSystem,
				normalizedPath,
				outputBuffer,
			)
		case web.AuditChangeKindCommitChanges:
			applyError = application.applyWebAuditCommitChanges(
				executionContext,
				dependencies.GitExecutor,
				normalizedPath,
				outputBuffer,
			)
		}
	default:
		dependencies, dependencyError := application.webTaskRunnerDependencies(outputBuffer, errorBuffer)
		if dependencyError != nil {
			applyError = dependencyError
			break
		}

		executionOutcome, applyError = executeWebAuditWorkflowChange(executionContext, dependencies.Workflow, normalizedPath, change, application.branchSyncConfiguration())
	}

	result.Stdout = outputBuffer.String()
	result.Stderr = errorBuffer.String()
	result.Status = webAuditChangeResultStatus(executionOutcome, applyError)
	if result.Status == webAuditChangeStatusFailedConstant {
		result.Status = webAuditChangeStatusFailedConstant
		result.Error = applyError.Error()
		return result
	}

	if result.Status == webAuditChangeStatusSkippedConstant {
		message = webAuditChangeSkippedMessage(change.Kind)
	} else {
		message = webAuditChangeMessage(change.Kind)
	}
	if len(message) > 0 {
		result.Message = message
	}

	return result
}

func (application *Application) repositoryCatalog(executionContext context.Context, launchRoots []string) web.RepositoryCatalog {
	workingDirectory, workingDirectoryError := os.Getwd()
	if workingDirectoryError != nil {
		return web.RepositoryCatalog{Error: workingDirectoryError.Error()}
	}

	gitExecutor, repositoryManager, dependencyError := application.webGitDependencies()
	if dependencyError != nil {
		return web.RepositoryCatalog{
			LaunchPath: workingDirectory,
			Error:      dependencyError.Error(),
		}
	}

	discoverer := reposdeps.ResolveRepositoryDiscoverer(nil)
	currentRepositoryRoot, currentRepositoryAvailable := application.currentRepositoryRoot(executionContext, gitExecutor, workingDirectory)
	if len(launchRoots) > 0 {
		return application.repositoryCatalogForLaunchRoots(
			executionContext,
			launchRoots,
			workingDirectory,
			gitExecutor,
			repositoryManager,
			discoverer,
		)
	}

	if currentRepositoryAvailable {
		explorerRoot := currentRepositoryExplorerRoot(currentRepositoryRoot)
		discoveredRepositories, discoverError := discoverer.DiscoverRepositories([]string{explorerRoot})
		if discoverError != nil || len(discoveredRepositories) == 0 {
			repositoryDescriptor := application.inspectRepository(executionContext, currentRepositoryRoot, 1, true, gitExecutor, repositoryManager)
			return web.RepositoryCatalog{
				LaunchPath:           workingDirectory,
				ExplorerRoot:         explorerRoot,
				LaunchMode:           webLaunchModeCurrentRepositoryConstant,
				SelectedRepositoryID: repositoryDescriptor.ID,
				Repositories:         []web.RepositoryDescriptor{repositoryDescriptor},
			}
		}

		repositoryDescriptors := make([]web.RepositoryDescriptor, 0, len(discoveredRepositories))
		selectedRepositoryID := ""
		for repositoryIndex, repositoryPath := range discoveredRepositories {
			contextCurrent := canonicalWebPath(repositoryPath) == canonicalWebPath(currentRepositoryRoot)
			repositoryDescriptor := application.inspectRepository(
				executionContext,
				repositoryPath,
				repositoryIndex+1,
				contextCurrent,
				gitExecutor,
				repositoryManager,
			)
			if contextCurrent {
				selectedRepositoryID = repositoryDescriptor.ID
			}
			repositoryDescriptors = append(repositoryDescriptors, repositoryDescriptor)
		}
		if len(selectedRepositoryID) == 0 && len(repositoryDescriptors) > 0 {
			selectedRepositoryID = repositoryDescriptors[0].ID
		}

		return web.RepositoryCatalog{
			LaunchPath:           workingDirectory,
			ExplorerRoot:         explorerRoot,
			LaunchMode:           webLaunchModeCurrentRepositoryConstant,
			SelectedRepositoryID: selectedRepositoryID,
			Repositories:         repositoryDescriptors,
		}
	}

	discoveredRepositories, discoverError := discoverer.DiscoverRepositories([]string{workingDirectory})
	if discoverError != nil {
		return web.RepositoryCatalog{
			LaunchPath: workingDirectory,
			Error:      discoverError.Error(),
		}
	}

	if len(discoveredRepositories) == 0 {
		return web.RepositoryCatalog{
			LaunchPath: workingDirectory,
			LaunchMode: webLaunchModeDiscoveredRepositoriesConstant,
			Error:      fmt.Sprintf(webNoRepositoriesErrorTemplateConstant, workingDirectory),
		}
	}

	repositoryDescriptors := make([]web.RepositoryDescriptor, 0, len(discoveredRepositories))
	for repositoryIndex, repositoryPath := range discoveredRepositories {
		repositoryDescriptors = append(
			repositoryDescriptors,
			application.inspectRepository(executionContext, repositoryPath, repositoryIndex+1, false, gitExecutor, repositoryManager),
		)
	}

	return web.RepositoryCatalog{
		LaunchPath:   workingDirectory,
		ExplorerRoot: workingDirectory,
		LaunchMode:   webLaunchModeDiscoveredRepositoriesConstant,
		Repositories: repositoryDescriptors,
	}
}

func (application *Application) repositoryCatalogForLaunchRoots(
	executionContext context.Context,
	launchRoots []string,
	workingDirectory string,
	gitExecutor execshellGitExecutor,
	repositoryManager webGitRepositoryManager,
	discoverer shared.RepositoryDiscoverer,
) web.RepositoryCatalog {
	normalizedRoots, launchPath := webLaunchRootsDetails(launchRoots)
	if len(normalizedRoots) == 0 {
		return web.RepositoryCatalog{
			LaunchPath:  workingDirectory,
			LaunchRoots: append([]string(nil), launchRoots...),
			Error:       fmt.Sprintf(webNoRepositoriesErrorTemplateConstant, workingDirectory),
		}
	}

	discoveredRepositories, discoverError := discoverer.DiscoverRepositories(normalizedRoots)
	if discoverError != nil {
		return web.RepositoryCatalog{
			LaunchPath:   launchPath,
			LaunchRoots:  append([]string(nil), normalizedRoots...),
			ExplorerRoot: launchPath,
			LaunchMode:   webLaunchModeConfiguredRootsConstant,
			Error:        discoverError.Error(),
		}
	}

	if len(discoveredRepositories) == 0 {
		return web.RepositoryCatalog{
			LaunchPath:   launchPath,
			LaunchRoots:  append([]string(nil), normalizedRoots...),
			ExplorerRoot: launchPath,
			LaunchMode:   webLaunchModeConfiguredRootsConstant,
		}
	}

	sort.Strings(discoveredRepositories)
	repositoryDescriptors, selectedRepositoryID := application.webRepositoryDescriptors(
		executionContext,
		discoveredRepositories,
		"",
		gitExecutor,
		repositoryManager,
	)

	return web.RepositoryCatalog{
		LaunchPath:           launchPath,
		LaunchRoots:          append([]string(nil), normalizedRoots...),
		ExplorerRoot:         launchPath,
		LaunchMode:           webLaunchModeConfiguredRootsConstant,
		SelectedRepositoryID: selectedRepositoryID,
		Repositories:         repositoryDescriptors,
	}
}

func (application *Application) webRepositoryDescriptors(
	executionContext context.Context,
	discoveredRepositories []string,
	currentRepositoryRoot string,
	gitExecutor execshellGitExecutor,
	repositoryManager webGitRepositoryManager,
) ([]web.RepositoryDescriptor, string) {
	repositoryDescriptors := make([]web.RepositoryDescriptor, 0, len(discoveredRepositories))
	selectedRepositoryID := ""
	currentRepositoryPath := canonicalWebPath(currentRepositoryRoot)

	for repositoryIndex, repositoryPath := range discoveredRepositories {
		contextCurrent := len(currentRepositoryPath) > 0 && canonicalWebPath(repositoryPath) == currentRepositoryPath
		repositoryDescriptor := application.inspectRepository(
			executionContext,
			repositoryPath,
			repositoryIndex+1,
			contextCurrent,
			gitExecutor,
			repositoryManager,
		)
		if contextCurrent {
			selectedRepositoryID = repositoryDescriptor.ID
		}
		repositoryDescriptors = append(repositoryDescriptors, repositoryDescriptor)
	}
	return repositoryDescriptors, selectedRepositoryID
}

func webLaunchRootsDetails(launchRoots []string) ([]string, string) {
	normalizedRoots := make([]string, 0, len(launchRoots))
	for _, launchRoot := range launchRoots {
		canonicalRoot := canonicalWebPath(launchRoot)
		if len(canonicalRoot) == 0 {
			continue
		}
		normalizedRoots = append(normalizedRoots, canonicalRoot)
	}

	return normalizedRoots, commonWebLaunchPath(normalizedRoots)
}

func commonWebLaunchPath(launchRoots []string) string {
	if len(launchRoots) == 0 {
		return ""
	}

	commonPath := canonicalWebPath(launchRoots[0])
	for _, launchRoot := range launchRoots[1:] {
		commonPath = sharedWebLaunchAncestorPath(commonPath, launchRoot)
		if len(commonPath) == 0 {
			return ""
		}
	}

	return commonPath
}

func sharedWebLaunchAncestorPath(basePath string, candidatePath string) string {
	normalizedBasePath := canonicalWebPath(basePath)
	normalizedCandidatePath := canonicalWebPath(candidatePath)
	if len(normalizedBasePath) == 0 || len(normalizedCandidatePath) == 0 {
		return ""
	}

	for {
		relativePath, relativePathError := filepath.Rel(normalizedBasePath, normalizedCandidatePath)
		if relativePathError == nil && relativeWebPathWithinBase(relativePath) {
			return normalizedBasePath
		}

		parentPath := filepath.Dir(normalizedBasePath)
		if parentPath == normalizedBasePath {
			return ""
		}
		normalizedBasePath = parentPath
	}
}

func relativeWebPathWithinBase(relativePath string) bool {
	if len(relativePath) == 0 || relativePath == "." {
		return true
	}

	normalizedRelativePath := filepath.Clean(relativePath)
	if normalizedRelativePath == ".." {
		return false
	}

	return !strings.HasPrefix(normalizedRelativePath, ".."+string(os.PathSeparator))
}

func currentRepositoryExplorerRoot(currentRepositoryRoot string) string {
	return currentRepositoryRoot
}

func canonicalWebPath(path string) string {
	if len(path) == 0 {
		return ""
	}

	absolutePath, absolutePathError := filepath.Abs(path)
	if absolutePathError != nil {
		return ""
	}

	return filepath.Clean(absolutePath)
}

func mapAuditInspectionRow(inspection audit.RepositoryInspection) web.AuditInspectionRow {
	row := audit.ReportRow(inspection)
	inspectionRow := web.AuditInspectionRow{
		Path:                   inspection.Path,
		FolderName:             row.FolderName,
		IsGitRepository:        inspection.IsGitRepository,
		FinalGitHubRepository:  row.FinalRepository,
		OriginRemoteStatus:     string(row.OriginRemoteStatus),
		NameMatches:            string(row.NameMatches),
		RemoteDefaultBranch:    row.RemoteDefaultBranch,
		LocalBranch:            row.LocalBranch,
		InSync:                 string(row.InSync),
		RemoteProtocol:         string(row.RemoteProtocol),
		OriginMatchesCanonical: string(row.OriginMatchesCanonical),
		WorktreeDirty:          string(row.WorktreeDirty),
		DirtyFiles:             row.DirtyFiles,
		DirtyFileEntries:       parseWebAuditDirtyFileEntries(inspection.WorktreeDirtyFiles),
	}
	switch inspection.HeadTagStatus {
	case audit.TernaryValueYes:
		inspectionRow.HeadTagged = new(true)
	case audit.TernaryValueNo:
		inspectionRow.HeadTagged = new(false)
	}
	inspectionRow.AvailableActions = webAuditActionOffers(inspectionRow)
	return inspectionRow
}

func webAuditActionOffers(row web.AuditInspectionRow) []web.AuditChangeKind {
	actions := make([]web.AuditChangeKind, 0, 6)
	if !row.IsGitRepository {
		if filepath.IsAbs(row.Path) && filepath.Dir(row.Path) != row.Path {
			actions = append(actions, web.AuditChangeKindDeleteFolder)
		}
		return actions
	}

	if row.NameMatches == string(audit.TernaryValueNo) {
		actions = append(actions, web.AuditChangeKindRenameFolder)
	}
	originConfigured := row.OriginRemoteStatus == string(audit.OriginRemoteStatusConfigured)
	if originConfigured && row.OriginMatchesCanonical == string(audit.TernaryValueNo) {
		actions = append(actions, web.AuditChangeKindUpdateCanonical)
	}
	if originConfigured && (row.RemoteProtocol == string(audit.RemoteProtocolSSH) || row.RemoteProtocol == string(audit.RemoteProtocolHTTPS)) {
		actions = append(actions, web.AuditChangeKindConvertProtocol)
	}
	if originConfigured && row.RemoteDefaultBranch != "" && row.LocalBranch != "" && row.InSync == string(audit.TernaryValueNo) {
		actions = append(actions, web.AuditChangeKindSyncWithRemote)
	}
	if row.WorktreeDirty == string(audit.TernaryValueYes) {
		if originConfigured && row.HeadTagged != nil && !*row.HeadTagged && matchesWebAuditDefaultBranch(row.LocalBranch, row.RemoteDefaultBranch) {
			actions = append(actions, web.AuditChangeKindUpdateChangelog)
		}
		actions = append(actions, web.AuditChangeKindCommitChanges)
	}
	return actions
}

func parseWebAuditDirtyFileEntries(worktreeDirtyFiles []string) []web.AuditDirtyFileEntry {
	entries := make([]web.AuditDirtyFileEntry, 0, len(worktreeDirtyFiles))
	for _, worktreeDirtyFile := range worktreeDirtyFiles {
		dirtyFileEntry, ok := parseWebAuditDirtyFileEntry(worktreeDirtyFile)
		if !ok {
			continue
		}
		entries = append(entries, dirtyFileEntry)
	}
	return entries
}

func parseWebAuditDirtyFileEntry(rawEntry string) (web.AuditDirtyFileEntry, bool) {
	trimmedEntry := strings.TrimSpace(rawEntry)
	if len(trimmedEntry) == 0 {
		return web.AuditDirtyFileEntry{}, false
	}

	if len(trimmedEntry) >= 2 {
		statusValue := strings.TrimSpace(trimmedEntry[:2])
		fileValue := strings.TrimSpace(trimmedEntry[2:])
		if len(statusValue) > 0 && len(fileValue) > 0 {
			return web.AuditDirtyFileEntry{
				Status: statusValue,
				File:   fileValue,
			}, true
		}
	}

	statusValue := strings.TrimSpace(trimmedEntry[:1])
	fileValue := strings.TrimSpace(trimmedEntry[1:])
	if len(statusValue) == 0 || len(fileValue) == 0 {
		return web.AuditDirtyFileEntry{}, false
	}

	return web.AuditDirtyFileEntry{
		Status: statusValue,
		File:   fileValue,
	}, true
}

func (application *Application) applyWebAuditCommitChanges(
	executionContext context.Context,
	gitExecutor shared.GitExecutor,
	repositoryPath string,
	outputWriter io.Writer,
) error {
	client, configuration, clientError := application.webCommitMessageClient()
	if clientError != nil {
		return fmt.Errorf("audit.commit.client %s: %w", repositoryPath, clientError)
	}

	message, commitError := syncflow.CommitPendingWork(executionContext, gitExecutor, repositoryPath, client, configuration.MaxTokens)
	if commitError != nil {
		return fmt.Errorf("audit.commit.apply %s: %w", repositoryPath, commitError)
	}
	if outputWriter != nil {
		_, err := fmt.Fprintf(outputWriter, webAuditChangeCommitMessageTemplateConstant, message)
		return err
	}
	return nil
}

func (application *Application) applyWebAuditUpdateChangelog(
	executionContext context.Context,
	gitExecutor shared.GitExecutor,
	fileSystem shared.FileSystem,
	repositoryPath string,
	outputWriter io.Writer,
) error {
	changelogEligibilityError := validateWebAuditChangelogEligibility(executionContext, gitExecutor, repositoryPath)
	if changelogEligibilityError != nil {
		return fmt.Errorf("audit.changelog.guard %s: %w", repositoryPath, changelogEligibilityError)
	}

	client, configuration, clientError := application.webChangelogMessageClient()
	if clientError != nil {
		return fmt.Errorf("audit.changelog.client %s: %w", repositoryPath, clientError)
	}

	versionValue, versionError := detectWebReleaseVersion(executionContext, gitExecutor, fileSystem, repositoryPath)
	if versionError != nil {
		return fmt.Errorf("audit.changelog.version %s: %w", repositoryPath, versionError)
	}

	releaseDateValue := time.Now().Format("2006-01-02")
	generator := internalchangelog.Generator{
		GitExecutor: gitExecutor,
		Client:      client,
		Logger:      application.logger,
	}
	result, generateError := generator.Generate(executionContext, internalchangelog.Options{
		RepositoryPath:  repositoryPath,
		Version:         versionValue,
		ReleaseDate:     releaseDateValue,
		IncludeWorktree: true,
		MaxTokens:       configuration.MaxTokens,
	})
	if generateError != nil {
		return fmt.Errorf("audit.changelog.generate %s: %w", repositoryPath, generateError)
	}

	changelogPath := filepath.Join(repositoryPath, webAuditChangelogFileNameConstant)
	currentContents, readError := fileSystem.ReadFile(changelogPath)
	if readError != nil && !errors.Is(readError, os.ErrNotExist) {
		return fmt.Errorf("audit.changelog.read %s: %w", changelogPath, readError)
	}

	nextContents, contentsError := upsertWebChangelogSection(string(currentContents), result.Section)
	if contentsError != nil {
		return fmt.Errorf("audit.changelog.section %s: %w", changelogPath, contentsError)
	}

	if writeError := fileSystem.WriteFile(changelogPath, []byte(nextContents), 0o644); writeError != nil {
		return fmt.Errorf("audit.changelog.write %s: %w", changelogPath, writeError)
	}

	if outputWriter != nil {
		_, _ = fmt.Fprintf(outputWriter, webAuditChangeUpdatedFileTemplateConstant, changelogPath)
		_, _ = fmt.Fprintln(outputWriter, strings.TrimSpace(result.Section))
	}
	return nil
}

func (application *Application) webCommitMessageClient() (llm.ChatClient, commitcmd.MessageConfiguration, error) {
	configuration := application.commitMessageConfiguration()
	client, clientError := application.newWebLLMClient(
		configuration.LLMProxy,
		configuration.MaxTokens,
		configuration.Effort,
		configuration.TimeoutSeconds,
		configuration.ConnectionProfiles,
	)
	return client, configuration, clientError
}

func (application *Application) webChangelogMessageClient() (llm.ChatClient, changelogcmd.MessageConfiguration, error) {
	configuration := application.changelogMessageConfiguration()
	client, clientError := application.newWebLLMClient(
		configuration.LLMProxy,
		configuration.MaxTokens,
		configuration.Effort,
		configuration.TimeoutSeconds,
		configuration.ConnectionProfiles,
	)
	return client, configuration, clientError
}

func (application *Application) newWebLLMClient(
	proxySelection llmclient.LLMProxySelection,
	maxTokens int,
	effort string,
	timeoutSeconds int,
	connectionProfiles llmclient.ConnectionProfiles,
) (llm.ChatClient, error) {
	runtimeConfiguration := llmclient.RuntimeConfig{
		Effort:              effort,
		MaxCompletionTokens: maxTokens,
		RequestTimeout:      time.Duration(timeoutSeconds) * time.Second,
	}

	return llmclient.NewPrioritizedFactory(
		connectionProfiles,
		proxySelection,
		runtimeConfiguration,
		application.llmClientFactory,
	)
}

func validateWebAuditChangelogEligibility(
	executionContext context.Context,
	gitExecutor shared.GitExecutor,
	repositoryPath string,
) error {
	defaultBranch, defaultBranchError := gitrepo.ResolveRemoteDefaultBranch(executionContext, gitExecutor, repositoryPath, shared.OriginRemoteNameConstant)
	if defaultBranchError != nil {
		return defaultBranchError
	}

	currentBranch, currentBranchError := webAuditCurrentBranch(executionContext, gitExecutor, repositoryPath)
	if currentBranchError != nil {
		return currentBranchError
	}

	if !matchesWebAuditDefaultBranch(currentBranch, defaultBranch) {
		return errors.New(webAuditChangeChangelogBranchRejected)
	}

	headTagged, headTaggedError := webAuditHeadTagged(executionContext, gitExecutor, repositoryPath)
	if headTaggedError != nil {
		return headTaggedError
	}
	if headTagged {
		return errors.New(webAuditChangeChangelogTaggedRejected)
	}

	return nil
}

func matchesWebAuditDefaultBranch(currentBranch string, defaultBranch string) bool {
	return defaultBranch != "" && currentBranch == defaultBranch
}

func webAuditCurrentBranch(
	executionContext context.Context,
	gitExecutor shared.GitExecutor,
	repositoryPath string,
) (string, error) {
	branchResult, branchError := gitExecutor.ExecuteGit(executionContext, execshell.CommandDetails{
		Arguments:        []string{gitSymbolicRefSubcommandConstant, gitSymbolicRefQuietArgumentConstant, gitShortArgumentConstant, gitHeadReferenceConstant},
		WorkingDirectory: repositoryPath,
	})
	if branchError != nil {
		return "", branchError
	}
	return strings.TrimSpace(branchResult.StandardOutput), nil
}

func webAuditHeadTagged(
	executionContext context.Context,
	gitExecutor shared.GitExecutor,
	repositoryPath string,
) (bool, error) {
	tagResult, tagError := gitExecutor.ExecuteGit(executionContext, execshell.CommandDetails{
		Arguments:        []string{webAuditGitTagSubcommandConstant, webAuditGitPointsAtArgumentConstant, gitHeadReferenceConstant},
		WorkingDirectory: repositoryPath,
	})
	if tagError != nil {
		return false, tagError
	}
	return strings.TrimSpace(tagResult.StandardOutput) != "", nil
}

func detectWebReleaseVersion(
	executionContext context.Context,
	gitExecutor shared.GitExecutor,
	fileSystem shared.FileSystem,
	repositoryPath string,
) (string, error) {
	changelogCandidate := ""
	changelogPath := filepath.Join(repositoryPath, webAuditChangelogFileNameConstant)
	if changelogContents, readError := fileSystem.ReadFile(changelogPath); readError == nil {
		changelogCandidate = findWebChangelogVersionCandidate(string(changelogContents))
	} else if !errors.Is(readError, os.ErrNotExist) {
		return "", readError
	}

	describeResult, describeError := gitExecutor.ExecuteGit(executionContext, execshell.CommandDetails{
		Arguments: []string{
			webAuditGitDescribeSubcommandConstant,
			webAuditGitDescribeTagsArgumentConstant,
			webAuditGitDescribeAbbrevArgumentConstant,
		},
		WorkingDirectory: repositoryPath,
	})
	if describeError == nil {
		tagCandidate := strings.TrimSpace(describeResult.StandardOutput)
		if nextVersion, ok := nextWebReleaseVersion(tagCandidate); ok {
			if strings.TrimSpace(changelogCandidate) == nextVersion {
				return changelogCandidate, nil
			}
			return nextVersion, nil
		}
	}

	if nextVersion, ok := nextWebReleaseVersion(changelogCandidate); ok {
		return nextVersion, nil
	}

	return webAuditDefaultReleaseVersionConstant, nil
}

func findWebChangelogVersionCandidate(contents string) string {
	for _, line := range strings.Split(strings.ReplaceAll(contents, "\r\n", "\n"), "\n") {
		trimmedLine := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmedLine, "## [") || !strings.HasSuffix(trimmedLine, "]") {
			continue
		}
		return strings.TrimSuffix(strings.TrimPrefix(trimmedLine, "## ["), "]")
	}
	return ""
}

func nextWebReleaseVersion(candidate string) (string, bool) {
	matches := webReleaseVersionPattern.FindStringSubmatch(strings.TrimSpace(candidate))
	if len(matches) == 0 {
		return "", false
	}

	majorValue, majorError := strconv.Atoi(matches[2])
	if majorError != nil {
		return "", false
	}
	minorValue, minorError := strconv.Atoi(matches[3])
	if minorError != nil {
		return "", false
	}
	patchValue, patchError := strconv.Atoi(matches[4])
	if patchError != nil {
		return "", false
	}

	prefixValue := matches[1]
	if prefixValue == "" {
		prefixValue = "v"
	}

	if matches[5] != "" {
		rcValue, rcError := strconv.Atoi(matches[5])
		if rcError != nil {
			return "", false
		}
		return fmt.Sprintf("%s%d.%d.%d-rc%d", prefixValue, majorValue, minorValue, patchValue, rcValue+1), true
	}

	return fmt.Sprintf("%s%d.%d.%d", prefixValue, majorValue, minorValue, patchValue+1), true
}

func upsertWebChangelogSection(existingContents string, section string) (string, error) {
	normalizedSection := strings.TrimSpace(strings.ReplaceAll(section, "\r\n", "\n"))
	if normalizedSection == "" {
		return "", errors.New("changelog section is required")
	}

	sectionLines := strings.Split(normalizedSection, "\n")
	headingLine := strings.TrimSpace(sectionLines[0])
	if !strings.HasPrefix(headingLine, "## ") {
		return "", errors.New("changelog section must start with a level-two heading")
	}

	normalizedExisting := strings.ReplaceAll(existingContents, "\r\n", "\n")
	if strings.TrimSpace(normalizedExisting) == "" {
		return "# Changelog\n\n" + normalizedSection + "\n", nil
	}

	sectionBlock := normalizedSection + "\n"
	headingExpression := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(headingLine) + `$`)
	if existingHeadingIndex := headingExpression.FindStringIndex(normalizedExisting); existingHeadingIndex != nil {
		nextHeadingExpression := regexp.MustCompile(`(?m)^## `)
		nextHeadingIndex := nextHeadingExpression.FindStringIndex(normalizedExisting[existingHeadingIndex[1]:])
		sectionEndIndex := len(normalizedExisting)
		if nextHeadingIndex != nil {
			sectionEndIndex = existingHeadingIndex[1] + nextHeadingIndex[0]
		}

		prefixValue := strings.TrimRight(normalizedExisting[:existingHeadingIndex[0]], "\n")
		suffixValue := strings.TrimLeft(normalizedExisting[sectionEndIndex:], "\n")
		rebuilt := prefixValue + "\n\n" + sectionBlock
		if suffixValue != "" {
			rebuilt += "\n" + suffixValue
		}
		return strings.TrimRight(rebuilt, "\n") + "\n", nil
	}

	if strings.HasPrefix(normalizedExisting, "# ") {
		lines := strings.Split(normalizedExisting, "\n")
		insertIndex := 1
		for insertIndex < len(lines) && strings.TrimSpace(lines[insertIndex]) == "" {
			insertIndex++
		}
		prefixLines := append([]string(nil), lines[:insertIndex]...)
		suffixLines := lines[insertIndex:]
		rebuiltLines := append(prefixLines, "")
		rebuiltLines = append(rebuiltLines, strings.Split(normalizedSection, "\n")...)
		if len(suffixLines) > 0 {
			rebuiltLines = append(rebuiltLines, "")
			rebuiltLines = append(rebuiltLines, suffixLines...)
		}
		return strings.TrimRight(strings.Join(rebuiltLines, "\n"), "\n") + "\n", nil
	}

	return normalizedSection + "\n\n" + strings.TrimLeft(normalizedExisting, "\n"), nil
}

func executeWebAuditWorkflowChange(
	executionContext context.Context,
	dependencies workflow.Dependencies,
	repositoryPath string,
	change web.AuditQueuedChange,
	syncConfiguration syncflow.CommandConfiguration,
) (workflow.ExecutionOutcome, error) {
	switch change.Kind {
	case web.AuditChangeKindRenameFolder:
		return executeWebAuditOperation(
			executionContext,
			dependencies,
			repositoryPath,
			&workflow.RenameOperation{
				RequireCleanWorktree: change.RequireClean,
				IncludeOwner:         change.IncludeOwner,
			},
		)
	case web.AuditChangeKindUpdateCanonical:
		return executeWebAuditOperation(
			executionContext,
			dependencies,
			repositoryPath,
			&workflow.CanonicalRemoteOperation{},
		)
	case web.AuditChangeKindConvertProtocol:
		sourceProtocol, sourceError := shared.ParseRemoteProtocol(change.SourceProtocol)
		if sourceError != nil {
			return workflow.ExecutionOutcome{}, errors.New(webAuditChangeProtocolMissingConstant)
		}
		targetProtocol, targetError := shared.ParseRemoteProtocol(change.TargetProtocol)
		if targetError != nil {
			return workflow.ExecutionOutcome{}, errors.New(webAuditChangeProtocolMissingConstant)
		}
		return executeWebAuditOperation(
			executionContext,
			dependencies,
			repositoryPath,
			&workflow.ProtocolConversionOperation{
				FromProtocol: sourceProtocol,
				ToProtocol:   targetProtocol,
			},
		)
	case web.AuditChangeKindSyncWithRemote:
		taskDefinition, taskDefinitionError := webAuditSyncTaskDefinition(change.SyncStrategy, syncConfiguration)
		if taskDefinitionError != nil {
			return workflow.ExecutionOutcome{}, taskDefinitionError
		}
		return executeWebAuditTasks(
			executionContext,
			dependencies,
			repositoryPath,
			[]workflow.TaskDefinition{taskDefinition},
		)
	default:
		return workflow.ExecutionOutcome{}, fmt.Errorf(webAuditChangeKindTemplateConstant, change.Kind)
	}
}

func executeWebAuditOperation(
	executionContext context.Context,
	dependencies workflow.Dependencies,
	repositoryPath string,
	operation workflow.Operation,
) (workflow.ExecutionOutcome, error) {
	executor := workflow.NewExecutor([]workflow.Operation{operation}, dependencies)
	return executor.Execute(
		executionContext,
		[]string{repositoryPath},
		workflow.RuntimeOptions{
			AssumeYes:           true,
			WorkflowParallelism: 1,
		},
	)
}

func executeWebAuditTasks(
	executionContext context.Context,
	dependencies workflow.Dependencies,
	repositoryPath string,
	definitions []workflow.TaskDefinition,
) (workflow.ExecutionOutcome, error) {
	runner := workflow.NewTaskRunner(dependencies)
	return runner.Run(
		executionContext,
		[]string{repositoryPath},
		definitions,
		workflow.RuntimeOptions{
			AssumeYes:           true,
			WorkflowParallelism: 1,
		},
	)
}

func webAuditSyncTaskDefinition(syncStrategy string, configuration syncflow.CommandConfiguration) (workflow.TaskDefinition, error) {
	options := syncflow.SyncTaskOptions{Remote: configuration.RemoteName, CommitMessage: configuration.CommitMessage, PullRequest: configuration.PullRequest}
	switch strings.TrimSpace(syncStrategy) {
	case "", web.AuditChangeSyncStrategyRequireClean:
		options.RequireClean = true
	case web.AuditChangeSyncStrategyStashChanges:
		options.Stash = true
	case web.AuditChangeSyncStrategyCommitChanges:
		options.Commit = true
	default:
		return workflow.TaskDefinition{}, fmt.Errorf(webAuditChangeSyncStrategyTemplateConstant, syncStrategy)
	}
	return syncflow.NewSyncTask("audit-sync", options), nil
}

func webAuditChangeMessage(kind web.AuditChangeKind) string {
	switch kind {
	case web.AuditChangeKindRenameFolder:
		return "Rename folder applied"
	case web.AuditChangeKindUpdateCanonical:
		return "Canonical remote updated"
	case web.AuditChangeKindConvertProtocol:
		return "Remote protocol updated"
	case web.AuditChangeKindSyncWithRemote:
		return "Repository synchronized with remote"
	case web.AuditChangeKindUpdateChangelog:
		return "Changelog updated"
	case web.AuditChangeKindCommitChanges:
		return "Changes committed"
	case web.AuditChangeKindDeleteFolder:
		return "Folder deleted"
	default:
		return ""
	}
}

func webAuditChangeSkippedMessage(kind web.AuditChangeKind) string {
	switch kind {
	case web.AuditChangeKindRenameFolder:
		return "Rename folder skipped"
	case web.AuditChangeKindUpdateCanonical:
		return "Canonical remote update skipped"
	case web.AuditChangeKindConvertProtocol:
		return "Remote protocol update skipped"
	case web.AuditChangeKindSyncWithRemote:
		return "Repository synchronization skipped"
	case web.AuditChangeKindUpdateChangelog:
		return "Changelog update skipped"
	case web.AuditChangeKindCommitChanges:
		return "Commit skipped"
	case web.AuditChangeKindDeleteFolder:
		return "Folder deletion skipped"
	default:
		return ""
	}
}

func webAuditChangeResultStatus(executionOutcome workflow.ExecutionOutcome, executionError error) string {
	if executionError != nil {
		return webAuditChangeStatusFailedConstant
	}
	if webAuditExecutionOutcomeContainsStepOutcome(executionOutcome, webAuditChangeStatusSkippedConstant) {
		return webAuditChangeStatusSkippedConstant
	}
	return webAuditChangeStatusSucceededConstant
}

func webAuditExecutionOutcomeContainsStepOutcome(executionOutcome workflow.ExecutionOutcome, outcomeLabel string) bool {
	if len(outcomeLabel) == 0 {
		return false
	}

	for _, stepOutcomeCounts := range executionOutcome.ReporterSummaryData.StepOutcomeCounts {
		if stepOutcomeCounts[outcomeLabel] > 0 {
			return true
		}
	}

	return false
}

func cmpWebAuditChangePriority(left web.AuditChangeKind, right web.AuditChangeKind) int {
	return webAuditChangePriority(left) - webAuditChangePriority(right)
}

func webAuditChangePriority(kind web.AuditChangeKind) int {
	switch kind {
	case web.AuditChangeKindUpdateCanonical:
		return 10
	case web.AuditChangeKindConvertProtocol:
		return 20
	case web.AuditChangeKindSyncWithRemote:
		return 30
	case web.AuditChangeKindUpdateChangelog:
		return 35
	case web.AuditChangeKindCommitChanges:
		return 36
	case web.AuditChangeKindDeleteFolder:
		return 50
	case web.AuditChangeKindRenameFolder:
		return 60
	default:
		return 100
	}
}

func (application *Application) webGitDependencies() (execshellGitExecutor, webGitRepositoryManager, error) {
	gitExecutor, executorError := reposdeps.ResolveGitExecutor(nil, application.logger, application.humanReadableLoggingEnabled())
	if executorError != nil {
		return nil, nil, executorError
	}

	repositoryManager, managerError := reposdeps.ResolveGitRepositoryManager(nil, gitExecutor)
	if managerError != nil {
		return nil, nil, managerError
	}

	return gitExecutor, repositoryManager, nil
}

func (application *Application) webTaskRunnerDependencies(outputWriter io.Writer, errorWriter io.Writer) (taskrunner.DependenciesResult, error) {
	return taskrunner.BuildDependencies(
		taskrunner.DependenciesConfig{
			LoggerProvider: func() *zap.Logger {
				return application.logger
			},
			HumanReadableLoggingProvider: application.humanReadableLoggingEnabled,
		},
		taskrunner.DependenciesOptions{
			Output:          outputWriter,
			Errors:          errorWriter,
			DisablePrompter: true,
		},
	)
}

func (application *Application) webAuditDependencies() (shared.RepositoryDiscoverer, execshellGitExecutor, webGitRepositoryManager, webGitHubMetadataResolver, error) {
	discoverer := reposdeps.ResolveRepositoryDiscoverer(nil)
	gitExecutor, repositoryManager, dependencyError := application.webGitDependencies()
	if dependencyError != nil {
		return nil, nil, nil, nil, dependencyError
	}

	githubResolver, resolverError := reposdeps.ResolveGitHubResolver(nil, gitExecutor)
	if resolverError != nil {
		return nil, nil, nil, nil, resolverError
	}

	return discoverer, gitExecutor, repositoryManager, githubResolver, nil
}

func (application *Application) currentRepositoryRoot(executionContext context.Context, gitExecutor execshellGitExecutor, workingDirectory string) (string, bool) {
	repositoryRootResult, repositoryRootError := gitExecutor.ExecuteGit(executionContext, execshell.CommandDetails{
		Arguments:        []string{gitRevParseSubcommandConstant, gitShowTopLevelArgumentConstant},
		WorkingDirectory: workingDirectory,
	})
	if repositoryRootError != nil {
		return "", false
	}

	repositoryRoot := strings.TrimSuffix(repositoryRootResult.StandardOutput, "\n")
	if len(repositoryRoot) == 0 {
		return "", false
	}

	return repositoryRoot, true
}

func (application *Application) inspectRepository(
	executionContext context.Context,
	repositoryPath string,
	repositoryIndex int,
	contextCurrent bool,
	gitExecutor execshellGitExecutor,
	repositoryManager webGitRepositoryManager,
) web.RepositoryDescriptor {
	return application.inspectRepositoryDescriptor(
		executionContext,
		repositoryPath,
		fmt.Sprintf(webRepositoryIDTemplateConstant, repositoryIndex),
		contextCurrent,
		gitExecutor,
		repositoryManager,
	)
}

func (application *Application) inspectDynamicRepository(
	executionContext context.Context,
	repositoryPath string,
	gitExecutor execshellGitExecutor,
	repositoryManager webGitRepositoryManager,
) web.RepositoryDescriptor {
	return application.inspectRepositoryDescriptor(
		executionContext,
		repositoryPath,
		dynamicWebRepositoryID(repositoryPath),
		false,
		gitExecutor,
		repositoryManager,
	)
}

func (application *Application) inspectRepositoryDescriptor(
	executionContext context.Context,
	repositoryPath string,
	repositoryID string,
	contextCurrent bool,
	gitExecutor execshellGitExecutor,
	repositoryManager webGitRepositoryManager,
) web.RepositoryDescriptor {
	descriptor := newWebRepositoryDescriptor(repositoryID, repositoryPath, contextCurrent)

	currentBranch, currentBranchError := repositoryManager.GetCurrentBranch(executionContext, descriptor.Path)
	if currentBranchError == nil {
		descriptor.CurrentBranch = strings.TrimSpace(currentBranch)
	} else {
		descriptor.Error = currentBranchError.Error()
	}

	cleanWorktree, cleanWorktreeError := repositoryManager.CheckCleanWorktree(executionContext, descriptor.Path)
	if cleanWorktreeError == nil {
		descriptor.Dirty = !cleanWorktree
	} else if len(descriptor.Error) == 0 {
		descriptor.Error = cleanWorktreeError.Error()
	}

	defaultBranch, defaultBranchError := resolveRepositoryDefaultBranch(executionContext, gitExecutor, descriptor.Path)
	if defaultBranchError == nil {
		descriptor.DefaultBranch = defaultBranch
	} else if len(descriptor.Error) == 0 {
		descriptor.Error = defaultBranchError.Error()
	}

	return descriptor
}

func newDynamicWebRepositoryDescriptor(repositoryPath string) web.RepositoryDescriptor {
	return newWebRepositoryDescriptor(dynamicWebRepositoryID(repositoryPath), repositoryPath, false)
}

func newWebRepositoryDescriptor(repositoryID string, repositoryPath string, contextCurrent bool) web.RepositoryDescriptor {
	return web.RepositoryDescriptor{
		ID:             strings.TrimSpace(repositoryID),
		Name:           filepath.Base(repositoryPath),
		Path:           repositoryPath,
		ContextCurrent: contextCurrent,
	}
}

func dynamicWebRepositoryID(repositoryPath string) string {
	normalizedRepositoryPath := canonicalWebPath(repositoryPath)
	hasher := fnv.New64a()
	_, _ = hasher.Write([]byte(normalizedRepositoryPath))
	return fmt.Sprintf(webDynamicRepositoryIDTemplateConstant, hasher.Sum64())
}

func resolveRepositoryDefaultBranch(executionContext context.Context, gitExecutor execshellGitExecutor, repositoryPath string) (string, error) {
	defaultBranchResult, defaultBranchError := gitExecutor.ExecuteGit(executionContext, execshell.CommandDetails{
		Arguments:        []string{gitSymbolicRefSubcommandConstant, gitSymbolicRefQuietArgumentConstant, gitShortArgumentConstant, gitOriginHeadReferenceConstant},
		WorkingDirectory: repositoryPath,
	})
	if defaultBranchError != nil {
		return "", defaultBranchError
	}

	trimmedDefaultBranch := strings.TrimSpace(defaultBranchResult.StandardOutput)
	trimmedDefaultBranch = strings.TrimPrefix(trimmedDefaultBranch, gitOriginPrefixConstant)

	if trimmedDefaultBranch == "" {
		return "", errors.New("origin default branch is unavailable")
	}
	return trimmedDefaultBranch, nil
}
