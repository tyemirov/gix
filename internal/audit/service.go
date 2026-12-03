package audit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/repos/shared"
	"github.com/tyemirov/gix/internal/repos/worktree"
)

const gitMetadataDirectoryNameConstant = ".git"

// Service coordinates repository discovery, reporting, and reconciliation.
type Service struct {
	discoverer   RepositoryDiscoverer
	gitManager   GitRepositoryManager
	gitExecutor  GitExecutor
	githubClient GitHubMetadataResolver
	outputWriter io.Writer
	errorWriter  io.Writer
}

// NewService constructs a Service using the provided dependencies.
func NewService(discoverer RepositoryDiscoverer, gitManager GitRepositoryManager, gitExecutor GitExecutor, githubClient GitHubMetadataResolver, outputWriter io.Writer, errorWriter io.Writer) *Service {
	return &Service{
		discoverer:   discoverer,
		gitManager:   gitManager,
		gitExecutor:  gitExecutor,
		githubClient: githubClient,
		outputWriter: outputWriter,
		errorWriter:  errorWriter,
	}
}

// Run executes the service according to the provided options.
func (service *Service) Run(executionContext context.Context, options CommandOptions) error {
	roots := options.Roots
	if len(roots) == 0 {
		return errors.New(missingRootsErrorMessageConstant)
	}

	inspections, inspectionError := service.DiscoverInspections(executionContext, roots, options.IncludeAllFolders, options.DebugOutput, options.InspectionDepth)
	if inspectionError != nil {
		return inspectionError
	}

	return WriteReport(service.outputWriter, options.ReportFormat, inspections)
}

// DiscoverInspections collects repository inspections for the provided roots.
func (service *Service) DiscoverInspections(executionContext context.Context, roots []string, includeAll bool, debug bool, inspectionDepth InspectionDepth) ([]RepositoryInspection, error) {
	normalizedRoots, rootsNormalizationError := normalizeRepositoryPaths(roots)
	if rootsNormalizationError != nil {
		return nil, rootsNormalizationError
	}

	repositories, discoveryError := service.discoverer.DiscoverRepositories(roots)
	if discoveryError != nil {
		return nil, discoveryError
	}

	normalizedRepositories, normalizationError := normalizeRepositoryPaths(repositories)
	if normalizationError != nil {
		return nil, normalizationError
	}

	filteredRepositories, filterError := shared.FilterIgnoredRepositories(executionContext, service.gitExecutor, normalizedRepositories)
	if filterError != nil {
		return nil, filterError
	}

	normalizedRepositories = filteredRepositories

	if debug {
		fmt.Fprintf(service.errorWriter, debugDiscoveredTemplate, len(repositories), strings.Join(roots, " "))
	}

	repositoryRootSet := make(map[string]struct{}, len(normalizedRepositories))
	for _, repositoryPath := range normalizedRepositories {
		repositoryRootSet[repositoryPath] = struct{}{}
	}

	candidatePaths := deduplicatePaths(normalizedRepositories)
	if includeAll {
		expandedCandidates, candidateError := collectAllFolders(roots)
		if candidateError != nil {
			return nil, candidateError
		}
		candidatePaths = mergeCandidatePaths(candidatePaths, expandedCandidates)
	}

	inspections := make([]RepositoryInspection, 0, len(candidatePaths))
	var failures []error

	for _, repositoryPath := range candidatePaths {
		if executionContext.Err() != nil {
			break
		}
		if includeAll && isPathWithinRepository(repositoryPath, repositoryRootSet) {
			continue
		}
		if debug {
			fmt.Fprintf(service.errorWriter, debugCheckingTemplate, repositoryPath)
		}

		folderName := relativeFolderName(repositoryPath, normalizedRoots)

		isRepository, repositoryError := service.isGitRepository(executionContext, repositoryPath)
		if !isRepository {
			if _, discovered := repositoryRootSet[repositoryPath]; discovered {
				if repositoryError == nil {
					repositoryError = errors.New("discovered repository is unavailable")
				}
				failures = append(failures, InspectionError{Path: repositoryPath, Operation: "repository probe", Cause: repositoryError})
				continue
			}
			if includeAll {
				inspections = append(inspections, buildNonRepositoryInspection(repositoryPath, folderName))
			}
			continue
		}

		inspection, inspectError := service.InspectWorktree(executionContext, repositoryPath, inspectionDepth)
		if inspectError != nil {
			failures = append(failures, inspectError)
			continue
		}
		if inspection == nil {
			continue
		}

		inspection.FolderName = folderName
		inspections = append(inspections, *inspection)
	}

	err := errors.Join(failures...)
	if cancellation := executionContext.Err(); cancellation != nil && !errors.Is(err, cancellation) {
		err = errors.Join(err, cancellation)
	}
	return inspections, err
}

// InspectWorktree inspects a verified worktree root. An unsupported origin yields no inspection.
func (service *Service) InspectWorktree(ctx context.Context, repositoryPath string, depth InspectionDepth) (*RepositoryInspection, error) {
	inspection, err := service.inspectRepository(ctx, repositoryPath, normalizeInspectionDepth(depth))
	if errors.Is(err, errNonGitHubOrigin) {
		return nil, nil
	}
	if err != nil {
		return nil, InspectionError{Path: repositoryPath, Operation: "state", Cause: err}
	}
	return &inspection, nil
}

func deduplicatePaths(paths []string) []string {
	seen := make(map[string]struct{})
	var unique []string
	for _, path := range paths {
		if _, exists := seen[path]; exists {
			continue
		}
		seen[path] = struct{}{}
		unique = append(unique, path)
	}
	sort.Strings(unique)
	return unique
}

func normalizeRepositoryPaths(paths []string) ([]string, error) {
	normalized := make([]string, 0, len(paths))
	for _, repositoryPath := range paths {
		cleanedPath := filepath.Clean(repositoryPath)
		if filepath.IsAbs(cleanedPath) {
			normalized = append(normalized, cleanedPath)
			continue
		}

		absolutePath, absoluteError := filepath.Abs(cleanedPath)
		if absoluteError != nil {
			return nil, fmt.Errorf("%s: %w", normalizeRepositoryPathErrorMessageConstant, absoluteError)
		}

		normalized = append(normalized, absolutePath)
	}

	return normalized, nil
}

func normalizeInspectionDepth(depth InspectionDepth) InspectionDepth {
	switch depth {
	case InspectionDepthMinimal:
		return InspectionDepthMinimal
	default:
		return InspectionDepthFull
	}
}

func (service *Service) isGitRepository(executionContext context.Context, repositoryPath string) (bool, error) {
	commandDetails := execshell.CommandDetails{
		Arguments:        []string{gitRevParseSubcommandConstant, gitIsInsideWorkTreeFlagConstant},
		WorkingDirectory: repositoryPath,
	}

	executionResult, executionError := service.gitExecutor.ExecuteGit(executionContext, commandDetails)
	if executionError != nil {
		return false, executionError
	}
	return strings.TrimSpace(executionResult.StandardOutput) == gitTrueOutputConstant, nil
}

func (service *Service) inspectRepository(executionContext context.Context, repositoryPath string, inspectionDepth InspectionDepth) (RepositoryInspection, error) {
	folderName := filepath.Base(repositoryPath)
	worktreeStatus, statusError := service.collectWorktreeStatus(executionContext, repositoryPath)
	if statusError != nil {
		return RepositoryInspection{}, fmt.Errorf("read worktree status: %w", statusError)
	}

	originURL, originError := service.gitManager.GetRemoteURL(executionContext, repositoryPath, shared.OriginRemoteNameConstant)
	if originError != nil {
		remoteResult, remoteError := service.gitExecutor.ExecuteGit(executionContext, execshell.CommandDetails{
			Arguments: []string{"remote"}, WorkingDirectory: repositoryPath,
		})
		if remoteError != nil {
			return RepositoryInspection{}, fmt.Errorf("read origin remote: %w", errors.Join(originError, remoteError))
		}
		for _, remote := range strings.Fields(remoteResult.StandardOutput) {
			if remote == shared.OriginRemoteNameConstant {
				return RepositoryInspection{}, fmt.Errorf("read origin remote: %w", originError)
			}
		}
	}
	if len(strings.TrimSpace(originURL)) == 0 {
		localBranch := ""
		headTagStatus := TernaryValueNotApplicable
		if inspectionDepth == InspectionDepthFull {
			branchName, localBranchError := service.gitManager.GetCurrentBranch(executionContext, repositoryPath)
			if localBranchError != nil {
				return RepositoryInspection{}, fmt.Errorf("read current branch: %w", localBranchError)
			}
			localBranch = sanitizeBranchName(branchName)
			headTagStatus = service.currentHeadTagStatus(executionContext, repositoryPath)
		}

		return RepositoryInspection{
			Path:                   repositoryPath,
			FolderName:             folderName,
			OriginURL:              "",
			OriginOwnerRepo:        "",
			CanonicalOwnerRepo:     "",
			FinalOwnerRepo:         "",
			DesiredFolderName:      folderName,
			OriginRemoteStatus:     OriginRemoteStatusMissing,
			RemoteProtocol:         RemoteProtocolOther,
			RemoteDefaultBranch:    "",
			LocalBranch:            localBranch,
			HeadTagStatus:          headTagStatus,
			InSyncStatus:           TernaryValueNotApplicable,
			OriginMatchesCanonical: TernaryValueNotApplicable,
			IsGitRepository:        true,
			WorktreeDirtyFiles:     worktreeStatus,
		}, nil
	}

	originOwnerRepo, remoteProtocol, ownerError := parseGitHubOrigin(originURL)
	if ownerError != nil {
		return RepositoryInspection{}, fmt.Errorf("parse origin remote: %w", ownerError)
	}

	canonicalOwnerRepo := ""
	remoteDefaultBranch := ""
	if service.githubClient != nil {
		metadata, metadataError := service.githubClient.ResolveRepoMetadata(executionContext, originOwnerRepo)
		if metadataError != nil {
			return RepositoryInspection{}, fmt.Errorf("resolve repository metadata: %w", metadataError)
		}
		canonicalOwnerRepo = strings.TrimSpace(metadata.NameWithOwner)
		remoteDefaultBranch = strings.TrimSpace(metadata.DefaultBranch)
	}

	if len(remoteDefaultBranch) == 0 {
		remoteDefaultBranch = service.resolveDefaultBranchFromGit(executionContext, repositoryPath)
	}

	localBranch := ""
	headTagStatus := TernaryValueNotApplicable
	inSyncStatus := TernaryValueNotApplicable
	if inspectionDepth == InspectionDepthFull {
		branchName, localBranchError := service.gitManager.GetCurrentBranch(executionContext, repositoryPath)
		if localBranchError != nil {
			return RepositoryInspection{}, fmt.Errorf("read current branch: %w", localBranchError)
		}
		localBranch = sanitizeBranchName(branchName)
		inSyncStatus = service.computeInSync(executionContext, repositoryPath, remoteDefaultBranch, localBranch, remoteProtocol)
		headTagStatus = service.currentHeadTagStatus(executionContext, repositoryPath)
	}

	finalOwnerRepo := originOwnerRepo
	if len(strings.TrimSpace(canonicalOwnerRepo)) > 0 {
		finalOwnerRepo = canonicalOwnerRepo
	}

	inspection := RepositoryInspection{
		Path:                   repositoryPath,
		FolderName:             folderName,
		OriginURL:              originURL,
		OriginOwnerRepo:        originOwnerRepo,
		CanonicalOwnerRepo:     canonicalOwnerRepo,
		FinalOwnerRepo:         finalOwnerRepo,
		DesiredFolderName:      finalRepositoryName(finalOwnerRepo),
		OriginRemoteStatus:     OriginRemoteStatusConfigured,
		RemoteProtocol:         remoteProtocol,
		RemoteDefaultBranch:    remoteDefaultBranch,
		LocalBranch:            localBranch,
		HeadTagStatus:          headTagStatus,
		InSyncStatus:           inSyncStatus,
		OriginMatchesCanonical: matchesCanonical(originOwnerRepo, canonicalOwnerRepo),
		IsGitRepository:        true,
		WorktreeDirtyFiles:     worktreeStatus,
	}
	return inspection, nil
}

func matchesCanonical(origin string, canonical string) TernaryValue {
	if len(strings.TrimSpace(origin)) == 0 || len(strings.TrimSpace(canonical)) == 0 {
		return TernaryValueNotApplicable
	}
	if ownerRepoCaseInsensitiveEqual(origin, canonical) {
		return TernaryValueYes
	}
	return TernaryValueNo
}

// ReportRow projects one inspection into the shared report representation.
func ReportRow(inspection RepositoryInspection) AuditReportRow {
	finalRepo := inspection.CanonicalOwnerRepo
	if len(strings.TrimSpace(finalRepo)) == 0 {
		finalRepo = inspection.OriginOwnerRepo
	}
	nameMatches := TernaryValueNotApplicable
	if inspection.IsGitRepository {
		nameMatches = TernaryValueNo
		folderBaseName := filepath.Base(inspection.FolderName)
		if len(inspection.DesiredFolderName) > 0 && inspection.DesiredFolderName == folderBaseName {
			nameMatches = TernaryValueYes
		}
	}

	remoteDefaultBranch := inspection.RemoteDefaultBranch
	localBranch := inspection.LocalBranch
	inSync := inspection.InSyncStatus
	remoteProtocol := inspection.RemoteProtocol
	originRemoteStatus := inspection.OriginRemoteStatus
	originMatches := inspection.OriginMatchesCanonical
	var worktreeDirty TernaryValue
	dirtyFilesValue := ""

	if !inspection.IsGitRepository {
		finalRepo = string(TernaryValueNotApplicable)
		originRemoteStatus = OriginRemoteStatusNotApplicable
		remoteDefaultBranch = string(TernaryValueNotApplicable)
		localBranch = string(TernaryValueNotApplicable)
		inSync = TernaryValueNotApplicable
		remoteProtocol = RemoteProtocolType(string(TernaryValueNotApplicable))
		originMatches = TernaryValueNotApplicable
		worktreeDirty = TernaryValueNotApplicable
	} else {
		if originRemoteStatus == OriginRemoteStatusMissing {
			finalRepo = string(TernaryValueNotApplicable)
			remoteProtocol = RemoteProtocolType(string(TernaryValueNotApplicable))
		}
		if len(inspection.WorktreeDirtyFiles) > 0 {
			worktreeDirty = TernaryValueYes
			dirtyFilesValue = strings.Join(inspection.WorktreeDirtyFiles, "; ")
		} else {
			worktreeDirty = TernaryValueNo
		}
	}
	return AuditReportRow{
		FolderName:             inspection.FolderName,
		FinalRepository:        finalRepo,
		OriginRemoteStatus:     originRemoteStatus,
		NameMatches:            nameMatches,
		RemoteDefaultBranch:    remoteDefaultBranch,
		LocalBranch:            localBranch,
		InSync:                 inSync,
		RemoteProtocol:         remoteProtocol,
		OriginMatchesCanonical: originMatches,
		WorktreeDirty:          worktreeDirty,
		DirtyFiles:             dirtyFilesValue,
	}
}

func relativeFolderName(path string, roots []string) string {
	cleanedPath := filepath.Clean(path)
	var bestRelative string
	for _, root := range roots {
		cleanedRoot := filepath.Clean(root)
		relativePath, relativeError := filepath.Rel(cleanedRoot, cleanedPath)
		if relativeError != nil {
			continue
		}
		if strings.HasPrefix(relativePath, "..") {
			continue
		}
		if relativePath == "." {
			baseName := filepath.Base(cleanedPath)
			if len(baseName) == 0 {
				continue
			}
			return baseName
		}
		relativePath = filepath.ToSlash(relativePath)
		if len(bestRelative) == 0 || len(relativePath) < len(bestRelative) {
			bestRelative = relativePath
		}
	}
	if len(bestRelative) > 0 {
		return bestRelative
	}
	return filepath.Base(cleanedPath)
}

func mergeCandidatePaths(existing []string, extras []string) []string {
	seen := make(map[string]struct{}, len(existing))
	for _, path := range existing {
		seen[path] = struct{}{}
	}
	for _, extra := range extras {
		cleaned := filepath.Clean(extra)
		if _, exists := seen[cleaned]; exists {
			continue
		}
		existing = append(existing, cleaned)
		seen[cleaned] = struct{}{}
	}
	sort.Strings(existing)
	return existing
}

func collectAllFolders(roots []string) ([]string, error) {
	seen := make(map[string]struct{})
	var folders []string

	for _, root := range roots {
		absoluteRoot, absoluteError := filepath.Abs(root)
		if absoluteError != nil {
			return nil, absoluteError
		}

		directoryEntries, readError := os.ReadDir(absoluteRoot)
		if readError != nil {
			return nil, readError
		}

		for _, directoryEntry := range directoryEntries {
			if directoryEntry.Type()&fs.ModeSymlink != 0 {
				continue
			}
			if !directoryEntry.IsDir() {
				continue
			}
			if directoryEntry.Name() == gitMetadataDirectoryNameConstant {
				continue
			}

			folderPath := filepath.Join(absoluteRoot, directoryEntry.Name())
			cleanedFolderPath := filepath.Clean(folderPath)
			if _, exists := seen[cleanedFolderPath]; exists {
				continue
			}
			seen[cleanedFolderPath] = struct{}{}
			folders = append(folders, cleanedFolderPath)
		}
	}

	sort.Strings(folders)
	return folders, nil
}

func buildNonRepositoryInspection(path string, folderName string) RepositoryInspection {
	placeholder := string(TernaryValueNotApplicable)

	return RepositoryInspection{
		Path:                   filepath.Clean(path),
		FolderName:             folderName,
		OriginRemoteStatus:     OriginRemoteStatusNotApplicable,
		RemoteDefaultBranch:    placeholder,
		LocalBranch:            placeholder,
		HeadTagStatus:          TernaryValueNotApplicable,
		InSyncStatus:           TernaryValueNotApplicable,
		RemoteProtocol:         RemoteProtocolOther,
		OriginMatchesCanonical: TernaryValueNotApplicable,
		IsGitRepository:        false,
	}
}

func isPathWithinRepository(path string, repositories map[string]struct{}) bool {
	cleaned := filepath.Clean(path)
	if _, exists := repositories[cleaned]; exists {
		return false
	}
	for repositoryPath := range repositories {
		repositoryPrefix := repositoryPath + string(os.PathSeparator)
		if strings.HasPrefix(cleaned, repositoryPrefix) {
			return true
		}
	}
	return false
}

func (service *Service) resolveDefaultBranchFromGit(executionContext context.Context, repositoryPath string) string {
	remoteHeadReference := execshell.CommandDetails{
		Arguments:        remoteHeadSymbolicRefArguments(),
		WorkingDirectory: repositoryPath,
	}

	if executionResult, executionError := service.gitExecutor.ExecuteGit(executionContext, remoteHeadReference); executionError == nil {
		remoteReference := strings.TrimSpace(executionResult.StandardOutput)
		remoteReference = strings.TrimPrefix(remoteReference, fmt.Sprintf("refs/remotes/%s/", shared.OriginRemoteNameConstant))
		remoteReference = strings.TrimPrefix(remoteReference, refsHeadsPrefixConstant)
		if len(remoteReference) > 0 {
			return remoteReference
		}
	}

	return ""
}

func (service *Service) currentHeadTagStatus(executionContext context.Context, repositoryPath string) TernaryValue {
	tagDetails := execshell.CommandDetails{
		Arguments:        []string{gitTagSubcommandConstant, gitPointsAtFlagConstant, gitHeadReferenceConstant},
		WorkingDirectory: repositoryPath,
	}

	executionResult, executionError := service.gitExecutor.ExecuteGit(executionContext, tagDetails)
	if executionError != nil {
		return TernaryValueNotApplicable
	}
	if strings.TrimSpace(executionResult.StandardOutput) != "" {
		return TernaryValueYes
	}
	return TernaryValueNo
}

func (service *Service) computeInSync(executionContext context.Context, repositoryPath string, remoteDefaultBranch string, localBranch string, protocol RemoteProtocolType) TernaryValue {
	if len(remoteDefaultBranch) == 0 || len(localBranch) == 0 || !strings.EqualFold(remoteDefaultBranch, localBranch) {
		return TernaryValueNotApplicable
	}

	if protocol != RemoteProtocolGit && protocol != RemoteProtocolSSH {
		return TernaryValueNotApplicable
	}

	fetchDetails := execshell.CommandDetails{
		Arguments:        remoteFetchArguments(remoteDefaultBranch),
		WorkingDirectory: repositoryPath,
	}

	if _, fetchError := service.gitExecutor.ExecuteGit(executionContext, fetchDetails); fetchError != nil {
		return TernaryValueNotApplicable
	}

	upstreamRef := service.resolveUpstreamReference(executionContext, repositoryPath)

	headRevision, headError := service.resolveRevision(executionContext, repositoryPath, headRevisionArguments())
	if headError != nil {
		return TernaryValueNotApplicable
	}

	remoteRevision := service.resolveRemoteRevision(executionContext, repositoryPath, upstreamRef, remoteDefaultBranch)
	if len(remoteRevision) == 0 {
		return TernaryValueNotApplicable
	}

	if headRevision == remoteRevision {
		return TernaryValueYes
	}

	return TernaryValueNo
}

func (service *Service) collectWorktreeStatus(executionContext context.Context, repositoryPath string) ([]string, error) {
	if service.gitManager == nil {
		return nil, errors.New("repository manager is unavailable")
	}
	statusEntries, statusError := service.gitManager.WorktreeStatus(executionContext, repositoryPath)
	if statusError != nil {
		return nil, statusError
	}
	copied := make([]string, len(statusEntries))
	for entryIndex := range statusEntries {
		copied[entryIndex] = worktree.FormatStatusEntry(statusEntries[entryIndex])
	}
	return copied, nil
}

func (service *Service) resolveUpstreamReference(executionContext context.Context, repositoryPath string) string {
	upstreamDetails := execshell.CommandDetails{
		Arguments:        upstreamReferenceArguments(),
		WorkingDirectory: repositoryPath,
	}

	executionResult, executionError := service.gitExecutor.ExecuteGit(executionContext, upstreamDetails)
	if executionError != nil {
		return ""
	}
	return strings.TrimSpace(executionResult.StandardOutput)
}

func (service *Service) resolveRevision(executionContext context.Context, repositoryPath string, arguments []string) (string, error) {
	commandDetails := execshell.CommandDetails{
		Arguments:        arguments,
		WorkingDirectory: repositoryPath,
	}
	executionResult, executionError := service.gitExecutor.ExecuteGit(executionContext, commandDetails)
	if executionError != nil {
		return "", executionError
	}
	return strings.TrimSpace(executionResult.StandardOutput), nil
}

func (service *Service) resolveRemoteRevision(executionContext context.Context, repositoryPath string, upstreamRef string, branch string) string {
	if len(strings.TrimSpace(upstreamRef)) > 0 {
		revision, revisionError := service.resolveRevision(executionContext, repositoryPath, revisionArguments(upstreamRef))
		if revisionError == nil && len(revision) > 0 {
			return revision
		}
	}

	for _, reference := range fallbackRemoteRevisionReferences(branch) {
		revision, revisionError := service.resolveRevision(executionContext, repositoryPath, revisionArguments(reference))
		if revisionError == nil && len(revision) > 0 {
			return revision
		}
	}

	return ""
}
