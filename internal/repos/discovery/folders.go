package discovery

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const repositoryFolderDiscoveryError = "discover repository folders under %q: %w"

// RepositoryFolder identifies an immediate child that contains a Git repository.
type RepositoryFolder struct {
	Name         string
	IsRepository bool
}

type repositoryLocation uint8

type directoryReader func(string) ([]fs.DirEntry, error)

const (
	noRepository repositoryLocation = iota
	repositoryAtFolder
	repositoryBelowFolder
)

// DiscoverRepositoryFolders finds immediate child folders with Git repositories.
// Each child search stops as soon as its first repository is found.
func (discoverer *FilesystemRepositoryDiscoverer) DiscoverRepositoryFolders(ctx context.Context, root string) ([]RepositoryFolder, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf(repositoryFolderDiscoveryError, root, err)
	}
	rootInfo, err := os.Lstat(absoluteRoot)
	if err != nil {
		return nil, fmt.Errorf(repositoryFolderDiscoveryError, absoluteRoot, err)
	}
	if !rootInfo.IsDir() || rootInfo.Name() == gitMetadataDirectoryNameConstant {
		return nil, ctx.Err()
	}
	folders, err := discoverRepositoryFolders(ctx, absoluteRoot, os.ReadDir)
	if err != nil {
		return nil, fmt.Errorf(repositoryFolderDiscoveryError, absoluteRoot, err)
	}
	return folders, nil
}

func discoverRepositoryFolders(ctx context.Context, root string, readDirectory directoryReader) ([]RepositoryFolder, error) {
	entries, err := readRepositoryFolder(ctx, root, readDirectory)
	if err != nil {
		return nil, err
	}
	var folders []RepositoryFolder
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == gitMetadataDirectoryNameConstant {
			continue
		}
		location, err := findRepository(ctx, filepath.Join(root, entry.Name()), readDirectory)
		if err != nil {
			return nil, err
		}
		if location != noRepository {
			folders = append(folders, RepositoryFolder{Name: entry.Name(), IsRepository: location == repositoryAtFolder})
		}
	}
	return folders, nil
}

func findRepository(ctx context.Context, directory string, readDirectory directoryReader) (repositoryLocation, error) {
	entries, err := readRepositoryFolder(ctx, directory, readDirectory)
	if err != nil {
		return noRepository, err
	}
	for _, entry := range entries {
		if entry.Name() == gitMetadataDirectoryNameConstant {
			return repositoryAtFolder, nil
		}
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		location, err := findRepository(ctx, filepath.Join(directory, entry.Name()), readDirectory)
		if err != nil {
			return noRepository, err
		}
		if location != noRepository {
			return repositoryBelowFolder, nil
		}
	}
	return noRepository, nil
}

func readRepositoryFolder(ctx context.Context, directory string, readDirectory directoryReader) ([]fs.DirEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := readDirectory(directory)
	if err != nil {
		return nil, fmt.Errorf("read directory %q: %w", directory, err)
	}
	return entries, ctx.Err()
}
