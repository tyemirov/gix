package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tyemirov/gix/internal/web"
)

func TestWebDirectoryBrowserStopsOnCanceledListing(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	listing := NewApplication().newWebDirectoryBrowser()(ctx, root)
	require.Equal(t, root, listing.Path)
	require.Contains(t, listing.Error, context.Canceled.Error())
	require.Empty(t, listing.Folders)
}

func TestWebDirectoryBrowserRefreshesRepositoryFoldersAndDetails(t *testing.T) {
	root := canonicalPath(t, t.TempDir())
	browse := NewApplication().newWebDirectoryBrowser()
	ctx := context.Background()

	listing := browse(ctx, root)
	require.Empty(t, listing.Error)
	require.Empty(t, listing.Folders)
	container, err := os.MkdirTemp(root, "group ")
	require.NoError(t, err)
	repository := createTestRepository(t, filepath.Join(container, "nested repository "))
	runGitCommand(t, repository, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/master")

	listing = browse(ctx, root)
	require.Empty(t, listing.Error)
	require.Equal(t, []web.FolderDescriptor{{Name: filepath.Base(container), Path: container}}, listing.Folders)
	listing = browse(ctx, container)
	require.Empty(t, listing.Error)
	require.Len(t, listing.Folders, 1)
	initial := listing.Folders[0].Repository
	require.NotNil(t, initial)
	require.Empty(t, initial.Error)
	require.Equal(t, repository, initial.Path)
	require.Equal(t, "master", initial.CurrentBranch)
	require.Equal(t, "master", initial.DefaultBranch)
	require.False(t, initial.Dirty)

	createTestBranch(t, repository, "feature/refresh")
	runGitCommand(t, repository, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	readme, err := os.OpenFile(filepath.Join(repository, "README.md"), os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	_, writeErr := readme.WriteString("edited\n")
	require.NoError(t, readme.Close())
	require.NoError(t, writeErr)

	listing = browse(ctx, container)
	require.Empty(t, listing.Error)
	require.Len(t, listing.Folders, 1)
	updated := listing.Folders[0].Repository
	require.NotNil(t, updated)
	require.Empty(t, updated.Error)
	require.Equal(t, initial.ID, updated.ID)
	require.Equal(t, "feature/refresh", updated.CurrentBranch)
	require.Equal(t, "main", updated.DefaultBranch)
	require.True(t, updated.Dirty)

	moved := filepath.Join(root, "moved repository ")
	require.NoError(t, os.Rename(repository, moved))
	listing = browse(ctx, root)
	require.Empty(t, listing.Error)
	require.Len(t, listing.Folders, 1)
	require.Equal(t, moved, listing.Folders[0].Path)
	require.NotNil(t, listing.Folders[0].Repository)
	require.Equal(t, moved, listing.Folders[0].Repository.Path)
	require.Equal(t, updated.CurrentBranch, listing.Folders[0].Repository.CurrentBranch)
	listing = browse(ctx, container)
	require.Empty(t, listing.Error)
	require.Empty(t, listing.Folders)

	require.NoError(t, os.Rename(moved, filepath.Join(t.TempDir(), "moved repository ")))
	listing = browse(ctx, root)
	require.Empty(t, listing.Error)
	require.Empty(t, listing.Folders)
}

func TestWebRepositoryBrowserShowsLocalChangesWithoutOriginHead(t *testing.T) {
	root := t.TempDir()
	repository := createTestRepository(t, filepath.Join(root, "example"))
	require.NoError(t, os.WriteFile(filepath.Join(repository, "pending.txt"), []byte("pending"), 0o644))

	listing := NewApplication().newWebDirectoryBrowser()(t.Context(), root)
	require.Empty(t, listing.Error)
	require.Len(t, listing.Folders, 1)
	checkout := listing.Folders[0].Repository
	require.NotNil(t, checkout)
	require.Empty(t, checkout.Error)
	require.Empty(t, checkout.DefaultBranch)
	require.True(t, checkout.Dirty)
}
