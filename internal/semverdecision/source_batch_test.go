package semverdecision

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSourcePathBatchBoundsCommandArguments(t *testing.T) {
	requests := make([]ContextRequest, sourceBatchPathLimit+1)
	for index := range requests {
		requests[index].Path = "source.txt"
	}
	require.Equal(t, sourceBatchPathLimit, sourcePathBatchLength(requests))
	requests[0].Path = strings.Repeat("x", sourceBatchPathBytes/2-1)
	requests[1].Path = requests[0].Path
	require.Equal(t, 2, sourcePathBatchLength(requests))
}

func TestSourceBlobBatchBoundsBufferedBytes(t *testing.T) {
	blobs := []sourceBlob{
		{objectID: "first", objectType: gitBlobType, size: sourceBatchBlobBytes / 2},
		{objectID: "second", objectType: gitBlobType, size: sourceBatchBlobBytes / 2},
		{objectID: "third", objectType: gitBlobType, size: 1},
	}
	require.Equal(t, 2, sourceBlobBatchLength(blobs))
	blobs[0].size = sourceBatchBlobBytes + 1
	require.Equal(t, 1, sourceBlobBatchLength(blobs))
}

func TestReadSourceBlobBatchPreservesBytesAndFraming(t *testing.T) {
	first := sourceBlob{objectID: strings.Repeat("a", 40), objectType: gitBlobType, size: len("é\n界")}
	second := sourceBlob{objectID: strings.Repeat("b", 64), objectType: gitBlobType, size: 0}
	firstHeader := fmt.Sprintf("%s blob %d\n", first.objectID, first.size)
	secondRecord := second.objectID + " blob 0\n\n"
	validOutput := firstHeader + "é\n界\n" + secondRecord
	for _, scenario := range []struct {
		name, output string
		valid        bool
	}{
		{"multibyte and empty blobs", validOutput, true},
		{"missing object", first.objectID + " missing\n" + secondRecord, false},
		{"unexpected object", secondRecord + firstHeader + "é\n界\n", false},
		{"incorrect byte count", first.objectID + " blob 3\né\n界\n" + secondRecord, false},
		{"incorrect type", first.objectID + " tree 6\né\n界\n" + secondRecord, false},
		{"truncated blob", firstHeader + "é\n", false},
		{"missing final delimiter", strings.TrimSuffix(validOutput, "\n"), false},
		{"extra output", validOutput + secondRecord, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			executor := newDecisionGitExecutor("")
			executor.responses["cat-file --batch --buffer"] = scenario.output
			generator := Generator{GitExecutor: executor}
			contents, err := generator.readSourceBlobBatch(context.Background(), "/tmp/repo", []sourceBlob{first, second})
			if !scenario.valid {
				require.ErrorContains(t, err, "Git batch")
				require.Nil(t, contents)
				return
			}
			require.NoError(t, err)
			require.Equal(t, map[string]string{first.objectID: "é\n界", second.objectID: ""}, contents)
		})
	}
}

func TestReadCommittedSourcesRejectsBinaryBlob(t *testing.T) {
	executor := newDecisionGitExecutor("")
	executor.setSource("source456:sample.bin", gitBlobType, "data\x00not text")
	generator := Generator{GitExecutor: executor}
	visited := false
	err := generator.readCommittedSources(context.Background(), decisionOptions(), []ContextRequest{{Path: "sample.bin", Source: newSource, StartLine: 1, LineCount: 1}}, func(ContextRequest, string, bool) error {
		visited = true
		return nil
	})
	require.ErrorContains(t, err, `context path "sample.bin" contains unsupported binary source`)
	require.False(t, visited)
}
