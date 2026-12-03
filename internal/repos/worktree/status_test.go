package worktree_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/tyemirov/gix/internal/repos/worktree"
)

func TestFilterStatusEntriesKeepsLiteralPathDistinct(t *testing.T) {
	patterns := worktree.BuildIgnorePatterns([]string{"notes.tx?"})
	entries := []string{"M notes.txt", "M notes.txt "}
	require.Equal(t, []string{"M notes.txt "}, worktree.FilterStatusEntries(entries, patterns))
}
