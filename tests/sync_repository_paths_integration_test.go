package tests

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSyncKeepsLiteralRepositoryAndLinkedWorktreePaths(t *testing.T) {
	t.Parallel()

	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	for _, useLinkedCheckout := range []bool{false, true} {
		name := "primary checkout"
		if useLinkedCheckout {
			name = "linked checkout"
		}
		t.Run(name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			repository := filepath.Join(root, "repository ")
			adjacent := filepath.Join(root, "repository")
			remote := filepath.Join(root, "remote.git")
			createSyncGitHubBackedRepository(t, remote, repository)
			require.NoError(t, os.WriteFile(filepath.Join(repository, "README.md"), []byte("selected repository\n"), 0o644))
			runGit(t, repository, "add", "README.md")
			runGit(t, repository, "commit", "-m", "initial selected repository")
			runGit(t, repository, "push", "-u", "origin", "master")
			require.NoError(t, os.MkdirAll(adjacent, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(adjacent, "README.md"), []byte("adjacent repository sentinel\n"), 0o644))
			linked := filepath.Join(root, "linked checkout\t ")
			runGit(t, repository, "worktree", "add", "-b", "feature/literal-path", linked, "master")
			checkout, branch := repository, "master"
			if useLinkedCheckout {
				checkout, branch = linked, "feature/literal-path"
			}
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(writer, `{"choices":[{"message":{"role":"assistant","content":"fix: preserve literal repository paths"}}]}`)
			}))
			t.Cleanup(server.Close)
			configuration := writeDirtySyncMergedBranchConfiguration(t, server.URL)
			output, err := runBinaryIntegrationCommand(t, binary, checkout, map[string]string{pathEnvironmentVariableNameConstant: buildSyncMergedBranchExecutablePath(t)}, syncStateTransitionTimeout,
				[]string{"--config", configuration, "--roots", checkout, "sync", branch})
			require.NoError(t, err, output)
			require.Contains(t, output, "SYNCED:")
			require.Equal(t, "selected repository\n", runGit(t, remote, "show", branch+":README.md"))
			adjacentContents, err := os.ReadFile(filepath.Join(adjacent, "README.md"))
			require.NoError(t, err)
			require.Equal(t, "adjacent repository sentinel\n", string(adjacentContents))
			require.Contains(t, runGit(t, repository, "worktree", "list", "--porcelain", "-z"), "worktree "+linked+"\x00")
		})
	}
}
