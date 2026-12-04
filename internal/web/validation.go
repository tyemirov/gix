package web

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tyemirov/gix/internal/repos/shared"
)

var errAuditDeletionChanged = errors.New("folder deletion target changed. Inspect the folder again")
var errAuditCheckoutChanged = errors.New("checkout target changed. Inspect the checkout again")

type auditDeletion struct {
	path          string
	parent, entry os.FileInfo
}

type auditCheckout struct {
	path      string
	directory os.FileInfo
}

type auditDirectoryIdentities map[string]os.FileInfo

func normalizeAuditChangeRequest(request AuditChangeApplyRequest) (AuditChangeApplyRequest, error) {
	if len(request.Changes) == 0 {
		return AuditChangeApplyRequest{}, errors.New("queued audit changes are required")
	}
	normalized := AuditChangeApplyRequest{Changes: append([]AuditQueuedChange(nil), request.Changes...)}
	seen := make(map[string]struct{}, len(normalized.Changes))
	for index := range normalized.Changes {
		change := &normalized.Changes[index]
		if change.ID == "" {
			return AuditChangeApplyRequest{}, errors.New("queued change id is required")
		}
		if _, exists := seen[change.ID]; exists {
			return AuditChangeApplyRequest{}, fmt.Errorf("queued change id %q is duplicated", change.ID)
		}
		seen[change.ID] = struct{}{}
		if !filepath.IsAbs(change.Path) {
			return AuditChangeApplyRequest{}, fmt.Errorf("queued change %q requires an absolute path", change.ID)
		}
		change.Path = filepath.Clean(change.Path)
		switch change.Kind {
		case AuditChangeKindRenameFolder, AuditChangeKindUpdateCanonical, AuditChangeKindUpdateChangelog, AuditChangeKindCommitChanges:
		case AuditChangeKindConvertProtocol:
			if !supportsProtocolTransition(shared.RemoteProtocol(change.SourceProtocol), shared.RemoteProtocol(change.TargetProtocol)) {
				return AuditChangeApplyRequest{}, fmt.Errorf("queued change %q requires different ssh and https protocols", change.ID)
			}
		case AuditChangeKindSyncWithRemote:
			change.SyncStrategy = strings.TrimSpace(change.SyncStrategy)
			switch change.SyncStrategy {
			case "":
				change.SyncStrategy = AuditChangeSyncStrategyRequireClean
			case AuditChangeSyncStrategyRequireClean, AuditChangeSyncStrategyStashChanges, AuditChangeSyncStrategyCommitChanges:
			default:
				return AuditChangeApplyRequest{}, fmt.Errorf("queued change %q has an unsupported sync strategy", change.ID)
			}
		case AuditChangeKindDeleteFolder:
			if !change.ConfirmDelete || filepath.Dir(change.Path) == change.Path {
				return AuditChangeApplyRequest{}, fmt.Errorf("queued change %q requires folder deletion confirmation and a non-root path", change.ID)
			}
		default:
			return AuditChangeApplyRequest{}, fmt.Errorf("queued change %q has unsupported kind %q", change.ID, change.Kind)
		}
	}
	return normalized, nil
}

func resolveAuditInspectionTargets(ctx context.Context, paths []string) ([]AuditPathTarget, error) {
	targets := make([]AuditPathTarget, 0, len(paths))
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		physicalPath, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, fmt.Errorf("%w at %q: %w", ErrCheckoutUnavailable, path, err)
		}
		targets = append(targets, AuditPathTarget{Path: path, PhysicalPath: physicalPath})
	}
	return targets, nil
}

func validateAuditChangePaths(ctx context.Context, request AuditChangeApplyRequest) ([]AuditPathTarget, error) {
	targets := make([]AuditPathTarget, 0, len(request.Changes))
	directories := make(auditDirectoryIdentities)
	for _, change := range request.Changes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		resolvePath := change.Path
		if change.Kind == AuditChangeKindDeleteFolder {
			resolvePath = filepath.Dir(resolvePath)
		}
		physicalPath, err := canonicalAuditChangePath(resolvePath)
		if err != nil {
			return nil, fmt.Errorf("resolve queued change %q path: %w", change.ID, err)
		}
		if change.Kind == AuditChangeKindDeleteFolder {
			physicalPath = filepath.Join(physicalPath, filepath.Base(change.Path))
		}
		target := AuditPathTarget{Path: change.Path, PhysicalPath: physicalPath, Kind: change.Kind}
		for _, previous := range targets {
			relative, relativeError := filepath.Rel(previous.PhysicalPath, physicalPath)
			sameDestination := relativeError == nil && relative == "."
			aliasedDestination := sameDestination && previous.Path != change.Path
			duplicate := sameDestination && previous.Kind == change.Kind
			deletionOverlap, err := directories.deletionOverlaps(previous, target)
			if err != nil {
				return nil, err
			}
			if aliasedDestination || duplicate || deletionOverlap {
				return nil, fmt.Errorf("queued changes conflict at %s and %s", previous.Path, change.Path)
			}
		}
		targets = append(targets, target)
	}
	return targets, nil
}

func canonicalAuditChangePath(path string) (string, error) {
	current := path
	var missing []string
	for {
		canonical, err := filepath.EvalSymlinks(current)
		if err == nil {
			for index := len(missing) - 1; index >= 0; index-- {
				canonical = filepath.Join(canonical, missing[index])
			}
			return canonical, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}

func (directories auditDirectoryIdentities) deletionOverlaps(first, second AuditPathTarget) (bool, error) {
	if first.Kind == AuditChangeKindDeleteFolder {
		contains, err := directories.contains(first.PhysicalPath, second.PhysicalPath)
		if contains || err != nil {
			return contains, err
		}
	}
	if second.Kind == AuditChangeKindDeleteFolder {
		return directories.contains(second.PhysicalPath, first.PhysicalPath)
	}
	return false, nil
}

func (directories auditDirectoryIdentities) contains(parent, candidate string) (bool, error) {
	relative, err := filepath.Rel(parent, candidate)
	if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return true, nil
	}
	parentDirectory, err := directories.lookup(parent)
	if err != nil || parentDirectory == nil {
		return false, err
	}
	for current := candidate; ; current = filepath.Dir(current) {
		directory, err := directories.lookup(current)
		if err != nil {
			return false, err
		}
		if directory != nil && os.SameFile(directory, parentDirectory) {
			return true, nil
		}
		if filepath.Dir(current) == current {
			return false, nil
		}
	}
}

func (directories auditDirectoryIdentities) lookup(path string) (os.FileInfo, error) {
	if directory, known := directories[path]; known {
		return directory, nil
	}
	// A deletion names the last entry itself, including when it is a symlink.
	directory, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read audit directory %q: %w", path, err)
	}
	if err != nil || !directory.IsDir() {
		directory = nil
	}
	directories[path] = directory
	return directory, nil
}

func bindAuditChanges(ctx context.Context, request AuditChangeApplyRequest, targets []AuditPathTarget) (AuditChangeApplyRequest, error) {
	request.Changes = slices.Clone(request.Changes)
	for index, target := range targets {
		if err := ctx.Err(); err != nil {
			return AuditChangeApplyRequest{}, err
		}
		if err := request.Changes[index].bindTarget(target.PhysicalPath); err != nil {
			return AuditChangeApplyRequest{}, fmt.Errorf("%w at %q: %w", ErrCheckoutUnavailable, target.Path, err)
		}
	}
	return request, nil
}

func (change *AuditQueuedChange) bindTarget(path string) error {
	if change.Kind == AuditChangeKindDeleteFolder {
		deletion, err := captureAuditDeletion(path)
		if err != nil {
			return err
		}
		change.deletion = deletion
		return nil
	}
	directory, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !directory.IsDir() {
		return fmt.Errorf("expected a checkout directory at %q", path)
	}
	change.checkout = &auditCheckout{path: path, directory: directory}
	return nil
}

// CheckoutPath rechecks the selected checkout and returns its authorized physical path.
func (change AuditQueuedChange) CheckoutPath() (string, error) {
	if change.checkout == nil {
		return "", fmt.Errorf("checkout at %q has not been authorized", change.Path)
	}
	currentPath, err := filepath.EvalSymlinks(change.Path)
	if err != nil {
		return "", fmt.Errorf("%w at %q: %w", errAuditCheckoutChanged, change.Path, err)
	}
	if currentPath != change.checkout.path {
		return "", fmt.Errorf("%w at %q", errAuditCheckoutChanged, change.Path)
	}
	directory, err := os.Lstat(change.checkout.path)
	if err != nil {
		return "", fmt.Errorf("%w at %q: %w", errAuditCheckoutChanged, change.Path, err)
	}
	if !os.SameFile(directory, change.checkout.directory) {
		return "", fmt.Errorf("%w at %q", errAuditCheckoutChanged, change.Path)
	}
	return change.checkout.path, nil
}

func captureAuditDeletion(path string) (_ *auditDeletion, returnedError error) {
	root, err := openPhysicalAuditDirectory(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() { returnedError = errors.Join(returnedError, root.Close()) }()
	parent, err := root.Stat(".")
	if err != nil {
		return nil, err
	}
	entry, err := root.Lstat(filepath.Base(path))
	if err != nil {
		return nil, err
	}
	return &auditDeletion{path: path, parent: parent, entry: entry}, nil
}

// DeleteFolder removes the entry bound during the authorized operation preflight.
func (change AuditQueuedChange) DeleteFolder(ctx context.Context) error {
	if change.deletion == nil {
		return fmt.Errorf("delete folder %q: target has not been authorized", change.Path)
	}
	if err := change.deletion.remove(ctx, change.Path); err != nil {
		return fmt.Errorf("delete folder %q: %w", change.Path, err)
	}
	return nil
}

func (deletion *auditDeletion) remove(ctx context.Context, selectedPath string) (returnedError error) {
	parentPath := filepath.Dir(deletion.path)
	selectedParent, err := filepath.EvalSymlinks(filepath.Dir(selectedPath))
	if err != nil {
		return err
	}
	if selectedParent != parentPath {
		return errAuditDeletionChanged
	}
	root, err := openPhysicalAuditDirectory(parentPath)
	if err != nil {
		return err
	}
	defer func() { returnedError = errors.Join(returnedError, root.Close()) }()
	parent, err := root.Stat(".")
	if err != nil {
		return err
	}
	name := filepath.Base(deletion.path)
	entry, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !os.SameFile(parent, deletion.parent) || !os.SameFile(entry, deletion.entry) {
		return errAuditDeletionChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return root.RemoveAll(name)
}

func openPhysicalAuditDirectory(path string) (*os.Root, error) {
	volumeRoot := filepath.VolumeName(path) + string(filepath.Separator)
	root, err := os.OpenRoot(volumeRoot)
	if err != nil {
		return nil, err
	}
	if path == volumeRoot {
		return root, nil
	}
	// Every opened directory must match its direct entry in the physical path.
	for name := range strings.SplitSeq(strings.TrimPrefix(path, volumeRoot), string(filepath.Separator)) {
		child, openError := openDirectAuditDirectory(root, name)
		closeError := root.Close()
		if openError != nil {
			return nil, errors.Join(openError, closeError)
		}
		if closeError != nil {
			return nil, errors.Join(closeError, child.Close())
		}
		root = child
	}
	return root, nil
}

func openDirectAuditDirectory(root *os.Root, name string) (*os.Root, error) {
	entry, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	child, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	identity, err := child.Stat(".")
	if err == nil && !os.SameFile(identity, entry) {
		err = errAuditDeletionChanged
	}
	if err != nil {
		return nil, errors.Join(err, child.Close())
	}
	return child, nil
}
