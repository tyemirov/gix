package syncflow

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDirtyCommitClustersPreserveLiteralPathBytes(t *testing.T) {
	clusters := buildSyncCommitClusters([]string{
		"M  tracked.txt ",
		"?? notes/ draft.txt ",
		"R renamed.txt \x00 original.txt ",
	})
	require.Equal(t, []syncCommitCluster{
		{Root: " tracked.txt ", TrackedPaths: []string{" tracked.txt "}},
		{Root: "notes", UntrackedPaths: []string{"notes/ draft.txt "}},
		{Root: "renamed.txt ", TrackedPaths: []string{" original.txt ", "renamed.txt "}},
	}, clusters)
}

func TestDirtyCommitStagesLiteralPaths(t *testing.T) {
	executor := &branchCaptureExecutor{}
	cluster := syncCommitCluster{
		Root:           "notes",
		TrackedPaths:   []string{"notes/old plan.txt"},
		UntrackedPaths: []string{"notes/new plan.txt"},
	}
	require.NoError(t, stageStrictSyncDirtyCluster(context.Background(), executor, "/repo", cluster))
	require.Len(t, executor.commands, 3)
	for index, path := range []string{"notes/old plan.txt", "notes/new plan.txt"} {
		command := executor.commands[index+1]
		require.Equal(t, "1", command.EnvironmentVariables["GIT_LITERAL_PATHSPECS"])
		require.Equal(t, path, command.Arguments[len(command.Arguments)-1])
	}
}
