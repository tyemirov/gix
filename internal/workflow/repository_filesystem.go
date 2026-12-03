package workflow

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"

	"github.com/tyemirov/gix/internal/repos/shared"
)

func openRepositoryFileSystem(environment *Environment, path string) (shared.RepositoryFileSystem, error) {
	if environment == nil {
		return nil, errors.New("repository filesystem is not configured")
	}
	opener, ok := environment.FileSystem.(shared.RepositoryFileSystemOpener)
	if !ok {
		return nil, errors.New("filesystem must support anchored repository operations")
	}
	root, err := opener.OpenRepository(path)
	if err != nil {
		return nil, fmt.Errorf("open repository filesystem %s: %w", path, err)
	}
	return root, nil
}

func collectRepositoryReplacementTargets(fileSystem shared.RepositoryFileSystem, patterns []string) ([]string, error) {
	for _, pattern := range patterns {
		if !filepath.IsLocal(pattern) {
			return nil, fmt.Errorf("replacement pattern %q must stay inside the repository", pattern)
		}
		for _, segment := range splitPatternSegments(pattern) {
			if _, err := filepath.Match(segment, ""); err != nil {
				return nil, fmt.Errorf("replacement pattern %q: %w", pattern, err)
			}
		}
	}
	var paths []string
	err := fs.WalkDir(fileSystem.FS(), ".", func(path string, entry fs.DirEntry, walkError error) error {
		if walkError != nil {
			return walkError
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		for _, pattern := range patterns {
			matched, err := matchReplacementPattern(pattern, path)
			if err != nil {
				return err
			}
			if matched {
				paths = append(paths, filepath.FromSlash(path))
				break
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	return paths, nil
}
