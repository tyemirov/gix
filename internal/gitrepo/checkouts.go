package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/tyemirov/gix/internal/execshell"
)

var errWorktreeRootPathRequired = errors.New("worktree root path is required")

// WorktreeRoot identifies a selected path and its resolved filesystem path.
type WorktreeRoot struct {
	Path     string
	RealPath string
}

// ProbeWorktree reports whether Git recognizes the directory as part or all of a worktree.
func ProbeWorktree(ctx context.Context, executor GitCommandExecutor, path string) (insideWorktree bool, isRoot bool, err error) {
	result, err := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{"rev-parse", "--is-inside-work-tree", "--show-prefix"},
		WorkingDirectory: path,
	})
	if err != nil {
		return false, false, err
	}
	inside, prefix, _ := strings.Cut(result.StandardOutput, "\n")
	insideWorktree = strings.TrimSuffix(inside, "\r") == "true"
	// Git emits an empty prefix only for the root of a worktree.
	return insideWorktree, insideWorktree && (prefix == "\n" || prefix == "\r\n"), nil
}

// VerifyWorktreeRoot requires the literal directory to be the root of a Git worktree.
func VerifyWorktreeRoot(ctx context.Context, executor GitCommandExecutor, path string) error {
	if path == "" {
		return errWorktreeRootPathRequired
	}
	if gitEnvironmentSelectsWorktree() {
		if err := verifyEnvironmentWorktree(ctx, executor, path); err != nil {
			return err
		}
	}
	_, isRoot, err := ProbeWorktree(ctx, executor, path)
	if err != nil {
		return fmt.Errorf("verify Git worktree root %q: %w", path, err)
	}
	if !isRoot {
		return fmt.Errorf("%q is not a Git worktree root", path)
	}
	return nil
}

func gitEnvironmentSelectsWorktree() bool {
	for _, name := range [...]string{
		"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE",
		"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE",
	} {
		if os.Getenv(name) != "" {
			return true
		}
	}
	return false
}

func verifyEnvironmentWorktree(ctx context.Context, executor GitCommandExecutor, path string) error {
	// Git locator variables belong to the invoking checkout. With GIT_DIR alone,
	// running the probe in a different directory would report that directory as its root.
	result, err := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments: []string{"rev-parse", "--show-toplevel"},
	})
	if err != nil {
		return fmt.Errorf("resolve checkout selected by the Git environment: %w", err)
	}
	root := strings.TrimSuffix(result.StandardOutput, "\n")
	if runtime.GOOS == "windows" {
		root = strings.TrimSuffix(root, "\r")
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("resolve checkout selected by the Git environment: %w", err)
	}
	relative, err := filepath.Rel(canonicalRoot, path)
	if err != nil || relative != "." {
		return fmt.Errorf("the Git environment selects %q instead of %q", canonicalRoot, path)
	}
	return nil
}

// ResolveWorktreeRoots verifies the supplied worktree roots and keeps the first selection for each resolved path.
func ResolveWorktreeRoots(ctx context.Context, executor GitCommandExecutor, paths []string) ([]WorktreeRoot, error) {
	roots := make([]WorktreeRoot, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		if path == "" {
			return nil, errWorktreeRootPathRequired
		}
		absolutePath, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("resolve Git worktree root %q: %w", path, err)
		}
		realPath, err := filepath.EvalSymlinks(absolutePath)
		if err != nil {
			return nil, fmt.Errorf("resolve Git worktree root %q: %w", path, err)
		}
		key := realPath
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if _, exists := seen[key]; exists {
			continue
		}
		if err := VerifyWorktreeRoot(ctx, executor, realPath); err != nil {
			if realPath != absolutePath {
				return nil, fmt.Errorf("select checkout %q: %w", path, err)
			}
			return nil, err
		}
		seen[key] = struct{}{}
		roots = append(roots, WorktreeRoot{Path: absolutePath, RealPath: realPath})
	}
	return roots, nil
}
