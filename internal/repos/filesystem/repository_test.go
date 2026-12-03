package filesystem

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRepositoryWritePreservesOtherHardlinkContents(t *testing.T) {
	fixture := t.TempDir()
	repositoryPath := filepath.Join(fixture, "repository")
	require.NoError(t, os.Mkdir(repositoryPath, 0o755))
	outside := filepath.Join(fixture, "sentinel")
	require.NoError(t, os.WriteFile(outside, []byte("original"), 0o644))
	require.NoError(t, os.Link(outside, filepath.Join(repositoryPath, "file.txt")))
	root, err := (OSFileSystem{}).OpenRepository(repositoryPath)
	require.NoError(t, err)
	defer root.Close()
	require.NoError(t, root.WriteFile("file.txt", []byte("updated"), 0o644))
	content, err := os.ReadFile(outside)
	require.NoError(t, err)
	require.Equal(t, "original", string(content))
	updated, err := root.ReadFile("file.txt")
	require.NoError(t, err)
	require.Equal(t, "updated", string(updated))
}
