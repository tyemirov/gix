package web

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ValidateAuditChangeRequest validates and normalizes the complete mutation batch.
func ValidateAuditChangeRequest(request AuditChangeApplyRequest) (AuditChangeApplyRequest, error) {
	if len(request.Changes) == 0 {
		return AuditChangeApplyRequest{}, errors.New("queued audit changes are required")
	}
	normalized := AuditChangeApplyRequest{Changes: append([]AuditQueuedChange(nil), request.Changes...)}
	seen := make(map[string]struct{}, len(normalized.Changes))
	canonicalPaths := make([]string, len(normalized.Changes))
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
		canonicalPath, pathError := canonicalAuditChangePath(change.Path)
		if pathError != nil {
			return AuditChangeApplyRequest{}, fmt.Errorf("resolve queued change %q path: %w", change.ID, pathError)
		}
		canonicalPaths[index] = canonicalPath
		switch change.Kind {
		case AuditChangeKindRenameFolder, AuditChangeKindUpdateCanonical, AuditChangeKindUpdateChangelog, AuditChangeKindCommitChanges:
		case AuditChangeKindConvertProtocol:
			if (change.SourceProtocol != "ssh" && change.SourceProtocol != "https") || (change.TargetProtocol != "ssh" && change.TargetProtocol != "https") || change.SourceProtocol == change.TargetProtocol {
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
	for index, change := range normalized.Changes {
		for previousIndex, previous := range normalized.Changes[:index] {
			sameDestination := canonicalPaths[previousIndex] == canonicalPaths[index]
			aliasedDestination := sameDestination && previous.Path != change.Path
			duplicate := sameDestination && previous.Kind == change.Kind
			deletionOverlap := (previous.Kind == AuditChangeKindDeleteFolder && auditPathContains(canonicalPaths[previousIndex], canonicalPaths[index])) ||
				(change.Kind == AuditChangeKindDeleteFolder && auditPathContains(canonicalPaths[index], canonicalPaths[previousIndex]))
			if aliasedDestination || duplicate || deletionOverlap {
				return AuditChangeApplyRequest{}, fmt.Errorf("queued changes conflict at %s and %s", previous.Path, change.Path)
			}
		}
	}
	return normalized, nil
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

func auditPathContains(parent, candidate string) bool {
	relative, err := filepath.Rel(parent, candidate)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
