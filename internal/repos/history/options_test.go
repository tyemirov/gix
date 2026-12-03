package history_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tyemirov/gix/internal/repos/history"
	"github.com/tyemirov/gix/internal/repos/shared"
)

func TestNewPaths(t *testing.T) {
	t.Parallel()

	segments, err := history.NewPaths([]string{" notes.txt ", "notes.txt", "./nested/example.env", "nested/example.env"})
	require.NoError(t, err)
	require.Len(t, segments, 3)
	require.Equal(t, " notes.txt ", segments[0].String())
	require.Equal(t, "nested/example.env", segments[1].String())
	require.Equal(t, "notes.txt", segments[2].String())
}

func TestNewPathsRejectsInvalid(t *testing.T) {
	t.Parallel()

	_, err := history.NewPaths([]string{"../escape"})
	require.Error(t, err)
}

func TestNewOptionsRequiresPaths(t *testing.T) {
	t.Parallel()

	repoPath, err := shared.NewRepositoryPath("/tmp/repo")
	require.NoError(t, err)

	_, buildError := history.NewOptions(repoPath, []shared.RepositoryPathSegment{}, nil, false, false, false)
	require.Error(t, buildError)
}
