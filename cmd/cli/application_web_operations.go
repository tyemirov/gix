package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/gitrepo"
	"github.com/tyemirov/gix/internal/repos/discovery"
	"github.com/tyemirov/gix/internal/repos/protocol"
	"github.com/tyemirov/gix/internal/repos/shared"
	"github.com/tyemirov/gix/internal/repos/worktree"
	"github.com/tyemirov/gix/internal/web"
)

const originFetchURLSetting = "remote.origin.url"

var errWebOriginChanged = errors.New("origin changed after review. Prepare a new preview")

type reviewedCheckout struct {
	path       string
	gitDir     string
	commonDir  string
	folderInfo os.FileInfo
	gitInfo    os.FileInfo
	commonInfo os.FileInfo
}

func (application *Application) authorizeWebAuditPaths(launchRoots []string) web.AuditPathAuthorizer {
	return func(ctx context.Context, targets []web.AuditPathTarget) error {
		scope, err := application.webRepositoryScope(ctx, launchRoots)
		if err != nil {
			return err
		}
		roots, err := resolveWebWorkspaceRoots(scope)
		if err != nil {
			return err
		}
		for _, target := range targets {
			if err := ctx.Err(); err != nil {
				return err
			}
			if target.Kind != web.AuditChangeKindDeleteFolder {
				path, err := resolveWebWorkspacePath(target.Path, roots)
				if err != nil {
					return err
				}
				if path != target.PhysicalPath {
					return fmt.Errorf("%w at %q: path changed during authorization", web.ErrCheckoutUnavailable, target.Path)
				}
				continue
			}
			insideWorkspace := slices.ContainsFunc(roots, func(root string) bool {
				relative, err := filepath.Rel(root, target.PhysicalPath)
				return err == nil && relativeWebPathWithinBase(relative)
			})
			if !insideWorkspace {
				return fmt.Errorf("%w: %q", web.ErrTargetOutsideScope, target.Path)
			}
		}
		return nil
	}
}

func (application *Application) newWebOperationPlanner(launchRoots []string) func(context.Context, web.OperationPlanRequest) ([]web.OperationPlanTarget, error) {
	return func(ctx context.Context, request web.OperationPlanRequest) ([]web.OperationPlanTarget, error) {
		scope, err := application.webRepositoryScope(ctx, launchRoots)
		if err != nil {
			return nil, err
		}
		roots, err := resolveWebWorkspaceRoots(scope)
		if err != nil {
			return nil, err
		}
		git, repositories, err := application.webGitDependencies()
		if err != nil {
			return nil, err
		}
		paths, err := webOperationPaths(ctx, git, request, scope, roots)
		if err != nil {
			return nil, err
		}

		targets := make([]web.OperationPlanTarget, 0, len(paths))
		seenPaths := make(map[string]struct{}, len(paths))
		configTargets := make(map[string]string, len(paths))
		for _, requestedPath := range paths {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			target := web.OperationPlanTarget{Path: requestedPath, Status: web.OperationPlanBlocked}
			path, err := resolveWebWorkspacePath(requestedPath, roots)
			if errors.Is(err, web.ErrTargetOutsideScope) {
				return nil, err
			}
			if err != nil {
				target.Message = err.Error()
				targets = append(targets, target)
				continue
			}
			if _, seen := seenPaths[path]; seen {
				continue
			}
			seenPaths[path] = struct{}{}
			checkout, err := readReviewedCheckout(ctx, git, path)
			if err != nil {
				target.Message = err.Error()
				targets = append(targets, target)
				continue
			}
			target, configPath := prepareWebOriginTarget(ctx, git, repositories, checkout, request, target)
			if target.Status == web.OperationPlanReady {
				if previous, exists := configTargets[configPath]; exists {
					target.Status, target.Message, target.Apply = web.OperationPlanSkipped, "Shares origin configuration with "+previous+".", nil
				} else {
					configTargets[configPath] = target.Path
				}
			}
			targets = append(targets, target)
		}
		return targets, ctx.Err()
	}
}

func resolveWebWorkspaceRoots(scope web.RepositoryScope) ([]string, error) {
	roots := scope.LaunchRoots
	if len(roots) == 0 {
		roots = []string{scope.ExplorerRoot}
		if scope.LaunchMode == webLaunchModeCurrentRepositoryConstant && !scope.ExternalGitMetadata {
			// In current-checkout mode the explorer also exposes sibling checkouts.
			roots[0] = filepath.Dir(scope.ExplorerRoot)
		}
	}
	resolved := make([]string, 0, len(roots))
	for _, root := range roots {
		path, err := filepath.EvalSymlinks(root)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("resolve workspace root %q: %w", root, err)
		}
		resolved = append(resolved, path)
	}
	return resolved, nil
}

func resolveWebWorkspacePath(requestedPath string, roots []string) (string, error) {
	path, err := filepath.EvalSymlinks(requestedPath)
	if err != nil {
		return "", fmt.Errorf("%w at %q: %w", web.ErrCheckoutUnavailable, requestedPath, err)
	}
	for _, root := range roots {
		relative, err := filepath.Rel(root, path)
		if err == nil && relativeWebPathWithinBase(relative) {
			return path, nil
		}
	}
	return "", fmt.Errorf("%w: %q", web.ErrTargetOutsideScope, requestedPath)
}

func webOperationPaths(ctx context.Context, git execshellGitExecutor, request web.OperationPlanRequest, scope web.RepositoryScope, roots []string) ([]string, error) {
	if request.TargetKind == web.OperationTargetCheckouts {
		return request.Paths, nil
	}
	folders := make([]string, 0, len(request.Paths))
	for _, requestedPath := range request.Paths {
		path, err := resolveWebWorkspacePath(requestedPath, roots)
		if err != nil {
			return nil, err
		}
		folders = append(folders, path)
	}
	discoverer := discovery.NewFilesystemRepositoryDiscoverer()
	paths, err := discoverer.DiscoverRepositoriesContext(ctx, folders)
	if err != nil {
		return nil, err
	}
	if scope.ExternalGitMetadata && !slices.Contains(paths, scope.ExplorerRoot) {
		path, err := resolveWebWorkspacePath(scope.ExplorerRoot, roots)
		if err != nil {
			return nil, err
		}
		if slices.Contains(folders, path) && !slices.Contains(paths, path) {
			paths = append(paths, path)
			slices.Sort(paths)
		}
	}
	filtered, err := shared.FilterIgnoredRepositoriesInFolders(ctx, git, paths, folders)
	if err != nil {
		return nil, fmt.Errorf("filter ignored checkouts: %w", err)
	}
	return filtered, nil
}

func readReviewedCheckout(ctx context.Context, git execshellGitExecutor, path string) (reviewedCheckout, error) {
	if err := gitrepo.VerifyWorktreeRoot(ctx, git, path); err != nil {
		return reviewedCheckout{}, fmt.Errorf("%w at %q: %w", web.ErrCheckoutUnavailable, path, err)
	}
	result, err := git.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments: []string{"rev-parse", "--path-format=absolute", "--absolute-git-dir", "--git-common-dir"}, WorkingDirectory: path,
	})
	if err != nil {
		return reviewedCheckout{}, fmt.Errorf("read Git directory for %q: %w", path, err)
	}
	rawGitDir, rawCommonDir, found := strings.Cut(strings.TrimSuffix(result.StandardOutput, "\n"), "\n")
	if !found || !filepath.IsAbs(rawGitDir) || !filepath.IsAbs(rawCommonDir) {
		return reviewedCheckout{}, fmt.Errorf("expected absolute Git metadata directories for %q", path)
	}
	gitDir, err := filepath.EvalSymlinks(rawGitDir)
	if err != nil {
		return reviewedCheckout{}, fmt.Errorf("resolve Git directory for %q: %w", path, err)
	}
	commonDir, err := filepath.EvalSymlinks(rawCommonDir)
	if err != nil {
		return reviewedCheckout{}, fmt.Errorf("resolve Git directory for %q: %w", path, err)
	}
	folderInfo, err := os.Stat(path)
	if err != nil {
		return reviewedCheckout{}, fmt.Errorf("read checkout identity for %q: %w", path, err)
	}
	gitInfo, err := os.Stat(gitDir)
	if err != nil {
		return reviewedCheckout{}, fmt.Errorf("read Git directory identity for %q: %w", path, err)
	}
	commonInfo, err := os.Stat(commonDir)
	if err != nil {
		return reviewedCheckout{}, fmt.Errorf("read common Git directory identity for %q: %w", path, err)
	}
	return reviewedCheckout{
		path: path, gitDir: gitDir, commonDir: commonDir,
		folderInfo: folderInfo, gitInfo: gitInfo, commonInfo: commonInfo,
	}, nil
}

// prepareWebOriginTarget returns the resolved Git config path for a ready target.
func prepareWebOriginTarget(ctx context.Context, git execshellGitExecutor, repositories webGitRepositoryManager, checkout reviewedCheckout, request web.OperationPlanRequest, target web.OperationPlanTarget) (web.OperationPlanTarget, string) {
	path := checkout.path
	origin, err := readWebOriginURLs(ctx, git, path)
	switch {
	case err != nil:
		target.Message = err.Error()
		return target, ""
	case len(origin) == 0:
		target.Status, target.Message = web.OperationPlanSkipped, "No origin is configured."
		return target, ""
	}
	target.Current = protocol.DisplayOrigin(origin[0])
	repositoryPath, err := shared.NewRepositoryPath(path)
	if err != nil {
		target.Message = err.Error()
		return target, ""
	}
	preview, err := protocol.PreviewOrigin(repositoryPath, origin[0], request.SourceProtocol, request.TargetProtocol)
	switch {
	case err != nil:
		target.Message = err.Error()
		return target, ""
	case preview.Target == "":
		target.Status = web.OperationPlanSkipped
		target.Message = "Origin already uses " + strings.ToUpper(string(request.TargetProtocol)) + "."
		return target, ""
	}

	configured, err := reviewedOriginConfiguration(ctx, git, path, origin, preview.Target)
	if err != nil {
		target.Message = err.Error()
		return target, ""
	}
	configPath, err := resolveWebOriginConfigPath(checkout)
	if err != nil {
		target.Message = err.Error()
		return target, ""
	}
	sharedOrigin, err := checkoutHasLinkedWorktrees(checkout)
	if err != nil {
		target.Message = err.Error()
		return target, ""
	}
	target.Status, target.Proposed = web.OperationPlanReady, preview.Target
	if sharedOrigin {
		target.Message = "Updates origin for this repository and its linked checkouts."
	}
	requestedPath := target.Path
	review := webOriginReview{
		configPath: configPath, configured: configured, effective: origin, sharedOrigin: sharedOrigin,
	}
	target.Apply = func(applyCtx context.Context) error {
		return applyReviewedOrigin(applyCtx, git, repositories, checkout, requestedPath, review, preview)
	}
	return target, configPath
}

func checkoutHasLinkedWorktrees(checkout reviewedCheckout) (bool, error) {
	if checkout.gitDir != checkout.commonDir {
		return true, nil
	}
	entries, err := os.ReadDir(filepath.Join(checkout.commonDir, "worktrees"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("inspect linked checkouts at %q: %w", checkout.path, err)
	}
	return len(entries) > 0, nil
}

func readWebOriginURLs(ctx context.Context, git execshellGitExecutor, path string) ([]string, error) {
	result, err := git.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments: []string{"remote", "get-url", "--all", shared.OriginRemoteNameConstant}, WorkingDirectory: path,
	})
	if err == nil {
		return strings.Split(strings.TrimSuffix(result.StandardOutput, "\n"), "\n"), nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	names, listErr := git.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments: []string{"remote"}, WorkingDirectory: path,
	})
	if listErr == nil && !slices.Contains(strings.Fields(names.StandardOutput), shared.OriginRemoteNameConstant) {
		return nil, nil
	}
	return nil, errors.New("could not read the configured origin")
}

func reviewedOriginConfiguration(ctx context.Context, git execshellGitExecutor, path string, effective []string, proposed string) (string, error) {
	result, err := git.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments: []string{"config", "--local", "--no-includes", "--null", "--get-all", originFetchURLSetting}, WorkingDirectory: path,
	})
	if err != nil {
		return "", errors.New("could not read origin from local Git configuration")
	}
	configured := strings.Split(strings.TrimSuffix(result.StandardOutput, "\x00"), "\x00")
	if len(configured) != len(effective) || configured[0] != effective[0] || slices.Contains(configured[1:], configured[0]) {
		return "", errors.New("origin uses rewritten, included, or duplicate fetch URLs")
	}
	resolved, err := git.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments: []string{"ls-remote", "--get-url", proposed}, WorkingDirectory: path,
	})
	if err != nil || strings.TrimSuffix(resolved.StandardOutput, "\n") != proposed {
		return "", errors.New("the Git URL rewrite changes the proposed origin")
	}
	return result.StandardOutput, nil
}

func applyReviewedOrigin(ctx context.Context, git execshellGitExecutor, repositories webGitRepositoryManager, checkout reviewedCheckout, requestedPath string, review webOriginReview, preview protocol.OriginPreview) error {
	if err := verifyReviewedCheckout(ctx, git, checkout, requestedPath); err != nil {
		return err
	}
	manager := &webOriginManager{GitRepositoryManager: repositories, git: git, checkout: checkout, review: &review}
	err := protocol.Execute(ctx, protocol.Dependencies{GitManager: manager}, preview.Options)
	return errors.Join(err, manager.writeError)
}

func verifyReviewedCheckout(ctx context.Context, git execshellGitExecutor, checkout reviewedCheckout, requestedPath string) error {
	path, err := filepath.EvalSymlinks(requestedPath)
	if err != nil || path != checkout.path {
		return errors.New("checkout path changed after review. Prepare a new preview")
	}
	current, err := readReviewedCheckout(ctx, git, path)
	if err != nil || current.gitDir != checkout.gitDir || current.commonDir != checkout.commonDir ||
		!os.SameFile(current.folderInfo, checkout.folderInfo) || !os.SameFile(current.gitInfo, checkout.gitInfo) ||
		!os.SameFile(current.commonInfo, checkout.commonInfo) {
		return errors.New("checkout identity changed after review. Prepare a new preview")
	}
	return nil
}

type webOriginManager struct {
	shared.GitRepositoryManager
	git        execshellGitExecutor
	checkout   reviewedCheckout
	review     *webOriginReview
	writeError error
}

func (manager *webOriginManager) GetRemoteURL(ctx context.Context, path, name string) (string, error) {
	current, err := manager.GitRepositoryManager.GetRemoteURL(ctx, path, name)
	if manager.review != nil && (err != nil || current != manager.review.effective[0]) {
		return "", errWebOriginChanged
	}
	return current, err
}

func (manager *webOriginManager) SetRemoteURL(ctx context.Context, path, name, target string) error {
	if manager.review != nil {
		manager.writeError = manager.setReviewedOrigin(ctx, path, target)
		return manager.writeError
	}
	if err := verifyReviewedCheckout(ctx, manager.git, manager.checkout, path); err != nil {
		manager.writeError = err
		return err
	}
	arguments := []string{"--git-dir", manager.checkout.gitDir, "--work-tree", path, "remote", "set-url", name, target}
	_, manager.writeError = manager.git.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        arguments,
		WorkingDirectory: path,
	})
	return manager.writeError
}

func (application *Application) newWebCheckoutInspector(launchRoots []string) func(context.Context, string) (web.CheckoutDetails, error) {
	return func(ctx context.Context, requestedPath string) (web.CheckoutDetails, error) {
		scope, err := application.webRepositoryScope(ctx, launchRoots)
		if err != nil {
			return web.CheckoutDetails{}, err
		}
		roots, err := resolveWebWorkspaceRoots(scope)
		if err != nil {
			return web.CheckoutDetails{}, err
		}
		path, err := resolveWebWorkspacePath(requestedPath, roots)
		if err != nil {
			return web.CheckoutDetails{}, err
		}
		git, repositories, err := application.webGitDependencies()
		if err != nil {
			return web.CheckoutDetails{}, err
		}
		if err := gitrepo.VerifyWorktreeRoot(ctx, git, path); err != nil {
			return web.CheckoutDetails{}, fmt.Errorf("%w at %q: %w", web.ErrCheckoutUnavailable, path, err)
		}
		branch, err := repositories.GetCurrentBranch(ctx, path)
		if err != nil {
			return web.CheckoutDetails{}, fmt.Errorf("read branch at %q: %w", path, err)
		}
		dirty, err := repositories.WorktreeStatus(ctx, path)
		if err != nil {
			return web.CheckoutDetails{}, fmt.Errorf("read working tree at %q: %w", path, err)
		}
		origin, err := readWebOriginURLs(ctx, git, path)
		if err != nil {
			return web.CheckoutDetails{}, fmt.Errorf("inspect %q: %w", path, err)
		}
		head, err := git.ExecuteGit(ctx, execshell.CommandDetails{
			Arguments: []string{"rev-parse", "--verify", "--quiet", "--short", "HEAD"}, WorkingDirectory: path,
		})
		if err != nil && !webGitReferenceMissing(err) {
			return web.CheckoutDetails{}, fmt.Errorf("read HEAD at %q: %w", path, err)
		}
		details := web.CheckoutDetails{
			Path: requestedPath, CurrentBranch: branch, Head: strings.TrimSpace(head.StandardOutput),
			Changes: make([]web.AuditDirtyFileEntry, 0, len(dirty)),
		}
		for _, entry := range dirty {
			status, _, _ := strings.Cut(entry, " ")
			details.Changes = append(details.Changes, web.AuditDirtyFileEntry{
				Status: status, File: strings.Join(worktree.StatusEntryPaths(entry), " → "),
			})
		}
		if len(origin) > 0 {
			details.Origin = protocol.DisplayOrigin(origin[0])
		}
		return details, nil
	}
}

func webGitReferenceMissing(err error) bool {
	var failure execshell.CommandFailedError
	return errors.As(err, &failure) && failure.Result.ExitCode == 1
}
