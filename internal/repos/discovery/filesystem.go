package discovery

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
)

const gitMetadataDirectoryNameConstant = ".git"

// FilesystemRepositoryDiscoverer locates git repositories on disk.
type FilesystemRepositoryDiscoverer struct{}

// NewFilesystemRepositoryDiscoverer constructs a repository discoverer backed by filepath.WalkDir.
func NewFilesystemRepositoryDiscoverer() *FilesystemRepositoryDiscoverer {
	return &FilesystemRepositoryDiscoverer{}
}

// DiscoverRepositories walks the provided roots and returns directories containing a .git entry.
func (discoverer *FilesystemRepositoryDiscoverer) DiscoverRepositories(roots []string) ([]string, error) {
	return discoverer.DiscoverRepositoriesContext(context.Background(), roots)
}

// DiscoverRepositoriesContext walks repository roots until discovery completes or the context is canceled.
func (discoverer *FilesystemRepositoryDiscoverer) DiscoverRepositoriesContext(executionContext context.Context, roots []string) ([]string, error) {
	seen := make(map[string]struct{})
	var repositories []string

	for _, root := range roots {
		normalizedRoot, normalizationError := filepath.Abs(root)
		if normalizationError != nil {
			return nil, normalizationError
		}

		walkError := filepath.WalkDir(normalizedRoot, func(path string, directoryEntry fs.DirEntry, walkError error) error {
			if contextError := executionContext.Err(); contextError != nil {
				return contextError
			}
			if walkError != nil {
				return walkError
			}

			if directoryEntry.Name() != gitMetadataDirectoryNameConstant {
				return nil
			}

			repositoryPath := filepath.Clean(filepath.Dir(path))
			if _, alreadySeen := seen[repositoryPath]; alreadySeen {
				if directoryEntry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}

			seen[repositoryPath] = struct{}{}
			repositories = append(repositories, repositoryPath)

			if directoryEntry.IsDir() {
				return fs.SkipDir
			}
			return nil
		})
		if walkError != nil {
			return nil, fmt.Errorf("discover repositories under %q: %w", normalizedRoot, walkError)
		}
	}

	sort.Strings(repositories)
	return repositories, nil
}
