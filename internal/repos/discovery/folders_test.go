package discovery

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

type recordingFolderFS struct {
	fs.ReadDirFS
	reads    []string
	failures map[string]error
	onRead   func(string)
}

func (filesystem *recordingFolderFS) ReadDir(directory string) ([]fs.DirEntry, error) {
	directory = filepath.ToSlash(directory)
	filesystem.reads = append(filesystem.reads, directory)
	if filesystem.onRead != nil {
		filesystem.onRead(directory)
	}
	if err := filesystem.failures[directory]; err != nil {
		return nil, err
	}
	return filesystem.ReadDirFS.ReadDir(directory)
}

func TestDiscoverRepositoryFoldersStopsAfterProof(t *testing.T) {
	fixture := fstest.MapFS{
		".git/hidden/repository/.git":            {},
		"direct repository /.git":                {},
		"direct repository /nested/another/.git": {},
		"family/a-repository/.git/HEAD":          {},
		"family/a-repository/pkg/sub/notes.txt":  {},
		"family/z-other/deep/repository/.git":    {},
		"plain/data/note.txt":                    {},
	}
	baseline := &recordingFolderFS{ReadDirFS: fixture}
	require.NoError(t, fs.WalkDir(baseline, ".", func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && entry.Name() == gitMetadataDirectoryNameConstant {
			return fs.SkipDir
		}
		return nil
	}))
	require.Len(t, baseline.reads, 13)

	filesystem := &recordingFolderFS{ReadDirFS: fixture, failures: map[string]error{
		"direct repository /nested": errors.New("direct repository already found"),
		"family/z-other":            errors.New("descendant repository already found"),
	}}
	listing, err := discoverRepositoryFolders(context.Background(), ".", filesystem.ReadDir)
	require.NoError(t, err)
	require.True(t, listing.IsRepository)
	require.Equal(t, []RepositoryFolder{
		{Name: "direct repository ", IsRepository: true},
		{Name: "family"},
	}, listing.Folders)
	require.Equal(t, []string{".", "direct repository ", "family", "family/a-repository", "plain", "plain/data"}, filesystem.reads)
	t.Logf("Recursive walk read %d directories. Folder listing read %d.", len(baseline.reads), len(filesystem.reads))
}

func TestDiscoverRepositoryFoldersRecognizesRootGitFile(t *testing.T) {
	filesystem := &recordingFolderFS{ReadDirFS: fstest.MapFS{
		".git": {Data: []byte("gitdir: ../git-metadata\n")},
	}}
	listing, err := discoverRepositoryFolders(context.Background(), ".", filesystem.ReadDir)
	require.NoError(t, err)
	require.True(t, listing.IsRepository)
	require.Empty(t, listing.Folders)
	require.Equal(t, []string{"."}, filesystem.reads)
}

func TestDiscoverRepositoryFoldersReturnsSearchedDirectoryError(t *testing.T) {
	readError := errors.New("directory read failed")
	filesystem := &recordingFolderFS{
		ReadDirFS: fstest.MapFS{"available/.git": {}, "unavailable/placeholder": {}},
		failures:  map[string]error{"unavailable": readError},
	}
	listing, err := discoverRepositoryFolders(context.Background(), ".", filesystem.ReadDir)
	require.ErrorIs(t, err, readError)
	require.ErrorContains(t, err, "unavailable")
	require.Empty(t, listing)
	require.Equal(t, []string{".", "available", "unavailable"}, filesystem.reads)
}

func TestDiscoverRepositoryFoldersStopsWhenCanceledDuringSearch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	filesystem := &recordingFolderFS{
		ReadDirFS: fstest.MapFS{"first/.git": {}, "second/.git": {}},
		onRead: func(directory string) {
			if directory == "first" {
				cancel()
			}
		},
	}
	listing, err := discoverRepositoryFolders(ctx, ".", filesystem.ReadDir)
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, listing)
	require.Equal(t, []string{".", "first"}, filesystem.reads)
}

func TestDiscoverRepositoryFoldersPreservesRootHandling(t *testing.T) {
	root := t.TempDir()
	regular := filepath.Join(root, "file")
	file, err := os.Create(regular)
	require.NoError(t, err)
	require.NoError(t, file.Close())
	link := filepath.Join(root, "link")
	require.NoError(t, os.Symlink(root, link))
	metadata, err := os.MkdirTemp(root, "metadata-")
	require.NoError(t, err)
	gitDirectory := filepath.Join(root, gitMetadataDirectoryNameConstant)
	require.NoError(t, os.Rename(metadata, gitDirectory))

	discoverer := NewFilesystemRepositoryDiscoverer()
	repositoryListing, err := discoverer.DiscoverRepositoryFolders(context.Background(), root)
	require.NoError(t, err)
	require.True(t, repositoryListing.IsRepository)
	require.Empty(t, repositoryListing.Folders)
	for _, candidate := range []string{regular, link, gitDirectory} {
		listing, err := discoverer.DiscoverRepositoryFolders(context.Background(), candidate)
		require.NoError(t, err)
		require.Empty(t, listing)
	}
	missing := filepath.Join(root, "missing")
	listing, err := discoverer.DiscoverRepositoryFolders(context.Background(), missing)
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.ErrorContains(t, err, missing)
	require.Empty(t, listing)
}
