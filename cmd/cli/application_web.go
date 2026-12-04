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
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"

	changelogcmd "github.com/tyemirov/gix/cmd/cli/changelog"
	commitcmd "github.com/tyemirov/gix/cmd/cli/commit"
	"github.com/tyemirov/gix/internal/audit"
	"github.com/tyemirov/gix/internal/branches/syncflow"
	internalchangelog "github.com/tyemirov/gix/internal/changelog"
	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/gitrepo"
	"github.com/tyemirov/gix/internal/llmclient"
	reposdeps "github.com/tyemirov/gix/internal/repos/dependencies"
	"github.com/tyemirov/gix/internal/repos/discovery"
	"github.com/tyemirov/gix/internal/repos/shared"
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
	webRepositoryInspectionConcurrency          = 8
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

func newWebLaunchConfiguration(rawPortValue string, rawBindValue string) (webLaunchConfiguration, error) {
	portValue, portError := parseWebLaunchPort(rawPortValue)
	if portError != nil {
		return webLaunchConfiguration{}, portError
	}

	bindValue := strings.TrimSpace(rawBindValue)
	if bindValue == "" {
		return webLaunchConfiguration{}, errors.New(webBindRequiredConstant)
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

func (configuration webLaunchConfiguration) listenAddress() string {
	return net.JoinHostPort(configuration.bind, strconv.Itoa(configuration.port))
}

func (configuration webLaunchConfiguration) launchURL() string {
	return (&url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort(configuration.bind, strconv.Itoa(configuration.port)),
	}).String()
}

func (application *Application) newWebCommand() *cobra.Command {
	var bind, port string
	var configuration webLaunchConfiguration
	command := &cobra.Command{
		Use:   webCommandNameConstant,
		Short: "Start the local repository workspace",
		Long: `Serve the local repository workspace at http://127.0.0.1:8080 by default.
Use --roots to browse, audit, and review operations across one or more repositories.`,
		Example: "  gix web --roots ~/Development",
		Args: func(command *cobra.Command, arguments []string) error {
			if argumentError := cobra.NoArgs(command, arguments); argumentError != nil {
				return argumentError
			}
			var configurationError error
			configuration, configurationError = newWebLaunchConfiguration(port, bind)
			return configurationError
		},
		RunE: func(command *cobra.Command, _ []string) error {
			return application.runWebCommand(command, configuration)
		},
	}
	command.Flags().StringVar(&bind, webBindFlagNameConstant, webListenHostConstant, webBindFlagUsageConstant)
	command.Flags().StringVar(&port, webPortFlagNameConstant, webDefaultPortConstant, webPortFlagUsageConstant)
	return command
}

func (application *Application) runWebCommand(command *cobra.Command, configuration webLaunchConfiguration) error {
	launchRoots, launchRootsError := rootutils.FlagValues(command)
	if launchRootsError != nil {
		return launchRootsError
	}

	return application.webRunner(command.Context(), web.ServerOptions{
		Address: configuration.listenAddress(),
		OnListening: func(_ net.Addr) error {
			if _, writeError := fmt.Fprintf(command.OutOrStdout(), webLaunchMessageTemplateConstant, configuration.launchURL()); writeError != nil {
				return writeError
			}
			if application.webListenerReady != nil {
				application.webListenerReady()
			}
			return nil
		},
		LoadRepositoryScope: func(executionContext context.Context) (web.RepositoryScope, error) {
			return application.webRepositoryScope(executionContext, launchRoots)
		},
		LoadRepositories: func(executionContext context.Context) web.RepositoryCatalog {
			return application.repositoryCatalog(executionContext, launchRoots)
		},
		BrowseDirectories:   application.newWebDirectoryBrowser(),
		InspectAudit:        application.newWebAuditInspector(),
		ApplyAuditChanges:   application.newWebAuditChangeExecutor(),
		AuthorizeAuditPaths: application.authorizeWebAuditPaths(launchRoots),
		PlanOperation:       application.newWebOperationPlanner(launchRoots),
		InspectCheckout:     application.newWebCheckoutInspector(launchRoots),
	})
}

func (application *Application) launchWebInterface(executionContext context.Context, options web.ServerOptions) error {
	return web.Run(executionContext, options)
}

func (application *Application) newWebDirectoryBrowser() web.DirectoryBrowser {
	repositoryDiscoverer := discovery.NewFilesystemRepositoryDiscoverer()
	gitExecutor, repositoryManager, dependencyError := application.webGitDependencies()
	describeRepository := func(ctx context.Context, path string) *web.RepositoryDescriptor {
		if dependencyError != nil {
			repository := newDynamicWebRepositoryDescriptor(path)
			repository.Error = dependencyError.Error()
			return &repository
		}
		repository := application.inspectDynamicRepository(ctx, path, gitExecutor, repositoryManager)
		return &repository
	}

	return func(executionContext context.Context, path string) web.DirectoryListing {
		normalizedPath := canonicalWebPath(path)
		if len(normalizedPath) == 0 {
			return web.DirectoryListing{Error: webRepositoryPathRequiredErrorConstant}
		}

		discovered, discoverError := repositoryDiscoverer.DiscoverRepositoryFolders(executionContext, normalizedPath)
		if discoverError != nil {
			return web.DirectoryListing{Path: normalizedPath, Error: discoverError.Error()}
		}

		listing := web.DirectoryListing{Path: normalizedPath, Folders: make([]web.FolderDescriptor, 0, len(discovered.Folders))}
		if discovered.IsRepository {
			listing.Repository = describeRepository(executionContext, normalizedPath)
		}
		for _, discoveredFolder := range discovered.Folders {
			if err := executionContext.Err(); err != nil {
				return web.DirectoryListing{Path: normalizedPath, Error: err.Error()}
			}
			folder := web.FolderDescriptor{Name: discoveredFolder.Name, Path: filepath.Join(normalizedPath, discoveredFolder.Name)}
			if discoveredFolder.IsRepository {
				folder.Repository = describeRepository(executionContext, folder.Path)
			}
			listing.Folders = append(listing.Folders, folder)
		}
		if err := executionContext.Err(); err != nil {
			return web.DirectoryListing{Path: normalizedPath, Error: err.Error()}
		}

		return listing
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

		roots := slices.Clone(request.Roots)
		var inspections []audit.RepositoryInspection
		var inspectionError error
		if request.Exact {
			inspections, inspectionError = inspectWebAuditExactWorktrees(executionContext, gitExecutor, auditService, roots)
		} else {
			inspections, inspectionError = auditService.DiscoverInspections(executionContext, roots, request.IncludeAll, false, audit.InspectionDepthFull)
		}
		if inspectionError != nil {
			return web.AuditInspectionResponse{Roots: roots, Error: inspectionError.Error()}
		}

		rows := make([]web.AuditInspectionRow, 0, len(inspections))
		for inspectionIndex := range inspections {
			rows = append(rows, mapAuditInspectionRow(inspections[inspectionIndex]))
		}

		return web.AuditInspectionResponse{
			Roots: roots,
			Rows:  rows,
		}
	}
}

func inspectWebAuditExactWorktrees(ctx context.Context, executor gitrepo.GitCommandExecutor, service *audit.Service, paths []string) ([]audit.RepositoryInspection, error) {
	checkouts, err := gitrepo.ResolveWorktreeRoots(ctx, executor, paths)
	if err != nil {
		return nil, err
	}

	inspections := make([]audit.RepositoryInspection, 0, len(checkouts))
	for _, checkout := range checkouts {
		inspection, err := service.InspectWorktree(ctx, checkout.RealPath, audit.InspectionDepthFull)
		if err != nil {
			return nil, err
		}
		if inspection != nil {
			inspection.Path = checkout.Path
			inspections = append(inspections, *inspection)
		}
	}
	return inspections, nil
}

func (application *Application) newWebAuditChangeExecutor() web.AuditChangeExecutor {
	return func(executionContext context.Context, request web.AuditChangeApplyRequest) web.AuditChangeApplyResponse {
		changes := slices.Clone(request.Changes)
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
			if rootError := gitrepo.VerifyWorktreeRoot(executionContext, dependencies.GitExecutor, normalizedPath); rootError != nil {
				applyError = rootError
				break
			}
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

func (application *Application) webRepositoryScope(executionContext context.Context, launchRoots []string) (web.RepositoryScope, error) {
	workingDirectory, workingDirectoryError := os.Getwd()
	if workingDirectoryError != nil {
		return web.RepositoryScope{}, workingDirectoryError
	}

	if len(launchRoots) > 0 {
		normalizedRoots, launchPath := webLaunchRootsDetails(launchRoots)
		return web.RepositoryScope{
			LaunchPath:   launchPath,
			LaunchRoots:  normalizedRoots,
			ExplorerRoot: launchPath,
			LaunchMode:   webLaunchModeConfiguredRootsConstant,
		}, executionContext.Err()
	}

	gitExecutor, _, dependencyError := application.webGitDependencies()
	if dependencyError != nil {
		return web.RepositoryScope{}, dependencyError
	}
	scope := web.RepositoryScope{LaunchPath: workingDirectory, ExplorerRoot: workingDirectory, LaunchMode: webLaunchModeDiscoveredRepositoriesConstant}
	if currentRepositoryPath, found := application.currentRepositoryRoot(executionContext, gitExecutor, workingDirectory); found {
		scope.ExplorerRoot = currentRepositoryPath
		scope.LaunchMode = webLaunchModeCurrentRepositoryConstant
		_, metadataError := os.Lstat(filepath.Join(currentRepositoryPath, ".git"))
		if metadataError != nil && !errors.Is(metadataError, os.ErrNotExist) {
			return web.RepositoryScope{}, metadataError
		}
		scope.ExternalGitMetadata = errors.Is(metadataError, os.ErrNotExist)
	}
	return scope, executionContext.Err()
}

func (application *Application) repositoryCatalog(executionContext context.Context, launchRoots []string) web.RepositoryCatalog {
	scope, scopeError := application.webRepositoryScope(executionContext, launchRoots)
	catalog := web.RepositoryCatalog{RepositoryScope: scope}
	if scopeError != nil {
		catalog.Error = scopeError.Error()
		return catalog
	}

	gitExecutor, repositoryManager, dependencyError := application.webGitDependencies()
	if dependencyError != nil {
		catalog.Error = dependencyError.Error()
		return catalog
	}

	discoveryRoots := scope.LaunchRoots
	if len(discoveryRoots) == 0 {
		discoveryRoots = []string{scope.ExplorerRoot}
	}
	currentRepositoryPath := ""
	if scope.LaunchMode == webLaunchModeCurrentRepositoryConstant {
		currentRepositoryPath = scope.ExplorerRoot
	}

	discoverer := discovery.NewFilesystemRepositoryDiscoverer()
	repositories, discoverError := discoverer.DiscoverRepositoriesContext(executionContext, discoveryRoots)
	if contextError := executionContext.Err(); contextError != nil {
		catalog.Error = contextError.Error()
		return catalog
	}
	if discoverError != nil {
		catalog.Error = discoverError.Error()
		return catalog
	}
	// Git can identify the launch repository even when its metadata lives outside the checkout.
	if currentRepositoryPath != "" && !slices.Contains(repositories, currentRepositoryPath) {
		repositories = append(repositories, currentRepositoryPath)
		slices.Sort(repositories)
	}

	descriptors, selectedRepositoryID, inspectionError := application.webRepositoryDescriptors(
		executionContext, repositories, currentRepositoryPath, gitExecutor, repositoryManager,
	)
	if inspectionError != nil {
		catalog.Error = inspectionError.Error()
		return catalog
	}
	catalog.Repositories = descriptors
	catalog.SelectedRepositoryID = selectedRepositoryID
	return catalog
}

func (application *Application) webRepositoryDescriptors(
	executionContext context.Context,
	discoveredRepositories []string,
	currentRepositoryRoot string,
	gitExecutor execshellGitExecutor,
	repositoryManager webGitRepositoryManager,
) ([]web.RepositoryDescriptor, string, error) {
	repositoryDescriptors := make([]web.RepositoryDescriptor, len(discoveredRepositories))
	currentRepositoryPath := canonicalWebPath(currentRepositoryRoot)
	inspectionGroup, inspectionContext := errgroup.WithContext(executionContext)
	inspectionGroup.SetLimit(webRepositoryInspectionConcurrency)

	for repositoryIndex, repositoryPath := range discoveredRepositories {
		if inspectionContext.Err() != nil {
			break
		}
		inspectionGroup.Go(func() error {
			if contextError := inspectionContext.Err(); contextError != nil {
				return contextError
			}
			contextCurrent := currentRepositoryPath != "" && canonicalWebPath(repositoryPath) == currentRepositoryPath
			repositoryDescriptors[repositoryIndex] = application.inspectRepository(
				inspectionContext, repositoryPath, repositoryIndex+1, contextCurrent, gitExecutor, repositoryManager,
			)
			return inspectionContext.Err()
		})
	}
	if inspectionError := inspectionGroup.Wait(); inspectionError != nil {
		return nil, "", inspectionError
	}
	if contextError := executionContext.Err(); contextError != nil {
		return nil, "", contextError
	}
	for _, repository := range repositoryDescriptors {
		if repository.ContextCurrent {
			return repositoryDescriptors, repository.ID, nil
		}
	}
	return repositoryDescriptors, "", nil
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
	requestedPath := repositoryPath
	repositoryPath, err := filepath.EvalSymlinks(requestedPath)
	if err != nil {
		return fmt.Errorf("resolve changelog checkout %q: %w", requestedPath, err)
	}
	checkout, err := readReviewedCheckout(executionContext, gitExecutor, repositoryPath)
	if err != nil {
		return err
	}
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

	if err := verifyReviewedCheckout(executionContext, gitExecutor, checkout, requestedPath); err != nil {
		return fmt.Errorf("audit.changelog.write %s: %w", repositoryPath, err)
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
		return executeWebAuditRemoteOperation(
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
		return executeWebAuditRemoteOperation(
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

func executeWebAuditRemoteOperation(ctx context.Context, dependencies workflow.Dependencies, requestedPath string, operation workflow.Operation) (workflow.ExecutionOutcome, error) {
	path, err := filepath.EvalSymlinks(requestedPath)
	if err != nil {
		return workflow.ExecutionOutcome{}, fmt.Errorf("resolve origin checkout %q: %w", requestedPath, err)
	}
	checkout, err := readReviewedCheckout(ctx, dependencies.GitExecutor, path)
	if err != nil {
		return workflow.ExecutionOutcome{}, err
	}
	manager := &webOriginManager{GitRepositoryManager: dependencies.RepositoryManager, git: dependencies.GitExecutor, checkout: checkout}
	dependencies.RepositoryManager = manager
	outcome, err := executeWebAuditOperation(ctx, dependencies, path, operation)
	return outcome, errors.Join(err, manager.writeError)
}

func executeWebAuditOperation(
	executionContext context.Context,
	dependencies workflow.Dependencies,
	repositoryPath string,
	operation workflow.Operation,
) (workflow.ExecutionOutcome, error) {
	executor := workflow.NewExecutor([]workflow.Operation{operation}, dependencies)
	return executor.ExecuteExact(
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
	return runner.RunExact(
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

	if contextError := executionContext.Err(); contextError != nil {
		descriptor.Error = contextError.Error()
		return descriptor
	}
	currentBranch, currentBranchError := repositoryManager.GetCurrentBranch(executionContext, descriptor.Path)
	if currentBranchError == nil {
		descriptor.CurrentBranch = strings.TrimSpace(currentBranch)
	} else {
		descriptor.Error = currentBranchError.Error()
	}

	if contextError := executionContext.Err(); contextError != nil {
		descriptor.Error = contextError.Error()
		return descriptor
	}
	statusEntries, statusError := repositoryManager.WorktreeStatus(executionContext, descriptor.Path)
	if statusError == nil {
		descriptor.Dirty = len(statusEntries) > 0
	} else if len(descriptor.Error) == 0 {
		descriptor.Error = statusError.Error()
	}

	if contextError := executionContext.Err(); contextError != nil {
		descriptor.Error = contextError.Error()
		return descriptor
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
		// A local checkout can be healthy before it has a cached origin/HEAD.
		if webGitReferenceMissing(defaultBranchError) {
			return "", nil
		}
		return "", defaultBranchError
	}

	trimmedDefaultBranch := strings.TrimSpace(defaultBranchResult.StandardOutput)
	trimmedDefaultBranch = strings.TrimPrefix(trimmedDefaultBranch, gitOriginPrefixConstant)

	if trimmedDefaultBranch == "" {
		return "", errors.New("origin default branch is unavailable")
	}
	return trimmedDefaultBranch, nil
}
