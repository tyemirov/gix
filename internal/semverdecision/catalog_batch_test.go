package semverdecision

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/repos/shared"
)

type sourceGitRecorder struct {
	shared.GitExecutor
	commands []execshell.CommandDetails
}

func (recorder *sourceGitRecorder) ExecuteGit(ctx context.Context, command execshell.CommandDetails) (execshell.ExecutionResult, error) {
	recorder.commands = append(recorder.commands, command)
	return recorder.GitExecutor.ExecuteGit(ctx, command)
}

func TestChangedSourceCatalogBatchesGitReads(t *testing.T) {
	repository := t.TempDir()
	runGit := func(arguments ...string) string {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", repository}, arguments...)...)
		output, err := command.CombinedOutput()
		require.NoError(t, err, string(output))
		return strings.TrimSuffix(string(output), "\n")
	}
	write := func(name string, content string) {
		t.Helper()
		filename := filepath.Join(repository, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(filename), 0o755))
		require.NoError(t, os.WriteFile(filename, []byte(content), 0o644))
	}
	commit := func(message string) string {
		t.Helper()
		runGit("add", "--all")
		runGit("-c", "user.name=Gix Test", "-c", "user.email=gix-test@example.com", "-c", "commit.gpgSign=false", "commit", "-qm", message)
		return runGit("rev-parse", "HEAD")
	}
	runGit("init", "-q", "--initial-branch=main")
	runGit("config", "core.quotePath", "false")
	documents := make([]string, 12)
	for index := range 12 {
		documents[index] = fmt.Sprintf("doc-%02d.txt", index)
	}
	documents[11] = "pkg/doc-11\t[\"litérål\"].txt "
	for _, document := range documents {
		write(document, "α\nold")
	}
	write("removed.txt", "removed\n")
	boundary := commit("before")
	for _, document := range documents {
		write(document, "βeta\nanother\n")
	}
	write("added.txt", "added\n")
	require.NoError(t, os.Remove(filepath.Join(repository, "removed.txt")))
	source := commit("after")
	executor, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
	require.NoError(t, err)
	recorder := &sourceGitRecorder{GitExecutor: executor}
	generator := Generator{GitExecutor: recorder}

	catalog, err := generator.changedSourceCatalog(context.Background(), Options{RepositoryPath: repository, SinceReference: boundary, SourceReference: source})
	require.NoError(t, err)
	rows := strings.Split(strings.TrimSuffix(catalog, "\n"), "\n")[2:]
	require.Len(t, rows, 14)
	require.Contains(t, rows[0], `["added.txt",[false,0,0,0,`)
	for index, document := range documents {
		encodedDocument, err := json.Marshal(document)
		require.NoError(t, err)
		require.Contains(t, rows[index+1], fmt.Sprintf(`[%s,[true,2,5,3,`, encodedDocument))
		require.Contains(t, rows[index+1], `,[true,2,13,8,`)
	}
	require.Contains(t, rows[13], `["removed.txt",[true,1,8,8,`)
	require.Contains(t, rows[13], `,[false,0,0,0,`)
	require.Equal(t, 4, len(recorder.commands), "one diff, two tree lookups, and one blob batch")

	t.Run("tree in overlapping paths", func(t *testing.T) {
		visited := false
		err := generator.readCommittedSources(context.Background(), Options{RepositoryPath: repository, SinceReference: boundary, SourceReference: source}, []ContextRequest{
			{Path: "pkg", Source: newSource},
			{Path: documents[11], Source: newSource},
		}, func(ContextRequest, string, bool) error {
			visited = true
			return nil
		})
		require.ErrorContains(t, err, `context path "pkg" is not a committed blob`)
		require.False(t, visited)
	})
}
