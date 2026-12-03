package workflow

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseTaskFileModeReplace(t *testing.T) {
	for _, value := range []string{"replace", "  REPLACE  "} {
		mode, err := ParseTaskFileMode(value)
		require.NoError(t, err)
		require.Equal(t, TaskFileModeReplace, mode)
	}
	_, err := ParseTaskFileMode("unknown")
	require.Error(t, err)
}

func TestBuildTaskFilesPreservesContentBoundary(t *testing.T) {
	files, buildError := buildTaskFiles(newOptionReader(map[string]any{
		"files": []any{
			map[string]any{
				"path":    "LICENSE",
				"content": "# Exact text\n",
			},
		},
	}))

	require.NoError(t, buildError)
	require.Equal(t, "# Exact text\n", files[0].ContentTemplate)
}
