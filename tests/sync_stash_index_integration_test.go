package tests

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSyncStashConflictRestoresIndex(t *testing.T) {
	t.Parallel()
	const (
		sourceBranch    = "bugfix/stash-index"
		conflictPath    = "conflict.md"
		pendingPath     = "pending.txt"
		pendingContents = "untracked requirement\n"
		resolvedContent = "remote requirement\nlocal requirement\n"
	)
	type pendingWork struct {
		repository string
		write      func(path, contents string)
	}
	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	for _, scenario := range []struct {
		name             string
		prepare          func(t *testing.T, work pendingWork)
		status           string
		failGit          string
		removeUntracked  bool
		incomingDeletion bool
		resolvedStatus   string
		expectedRollback string
	}{
		{
			name: "unstaged changes",
			prepare: func(t *testing.T, work pendingWork) {
				work.write("clean.txt", "base\nunstaged\n")
			},
			status: " M clean.txt\n M conflict.md\n",
		},
		{
			name: "partly staged file",
			prepare: func(t *testing.T, work pendingWork) {
				work.write("clean.txt", "base\nstaged\n")
				runGit(t, work.repository, "add", "clean.txt")
				work.write("clean.txt", "base\nstaged\nunstaged\n")
			},
			status: "MM clean.txt\n M conflict.md\n",
		},
		{
			name: "every pending state",
			prepare: func(t *testing.T, work pendingWork) {
				work.write("clean.txt", "base\nstaged\n")
				work.write("added.txt", "staged addition\n")
				runGit(t, work.repository, "add", "clean.txt", "added.txt")
				runGit(t, work.repository, "rm", "--quiet", "removed.txt")
				require.NoError(t, os.Remove(filepath.Join(work.repository, "missing.txt")))
				work.write("intent.txt", "intent requirement\n")
				runGit(t, work.repository, "add", "--intent-to-add", "intent.txt")
				work.write(pendingPath, pendingContents)
			},
			status: "A  added.txt\nM  clean.txt\n M conflict.md\n A intent.txt\n D missing.txt\nD  removed.txt\n?? pending.txt\n",
		},
		{
			name: "file deleted at the destination",
			prepare: func(t *testing.T, work pendingWork) {
				work.write("clean.txt", "base\nunstaged\n")
			},
			status:           " M clean.txt\n M conflict.md\n",
			incomingDeletion: true,
			resolvedStatus:   " M clean.txt\n?? conflict.md\n",
		},
		{
			name: "staged change conflict",
			prepare: func(t *testing.T, work pendingWork) {
				runGit(t, work.repository, "add", conflictPath)
				work.write("clean.txt", "base\nunstaged\n")
			},
			status:           " M clean.txt\nM  conflict.md\n",
			expectedRollback: "strict sync stash apply failed without an unmerged index",
		},
		{
			name: "index restoration failure",
			prepare: func(t *testing.T, work pendingWork) {
				work.write("clean.txt", "base\nstaged\n")
				runGit(t, work.repository, "add", "clean.txt")
				work.write("clean.txt", "base\nstaged\nunstaged\n")
			},
			status:           "MM clean.txt\n M conflict.md\n",
			failGit:          "read-tree -m",
			expectedRollback: "simulated git failure",
		},
		{
			name: "untracked restoration failure",
			prepare: func(t *testing.T, work pendingWork) {
				work.write(pendingPath, pendingContents)
			},
			status:           " M conflict.md\n?? pending.txt\n",
			removeUntracked:  true,
			expectedRollback: "verify restored strict sync untracked files",
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fixture := createSyncMergedBranchFixture(t, sourceBranch)
			repository := fixture.RepositoryPath
			write := func(path, contents string) {
				t.Helper()
				require.NoError(t, os.WriteFile(filepath.Join(repository, path), []byte(contents), 0o644))
			}
			runGit(t, repository, "switch", "master")
			for _, path := range []string{"clean.txt", conflictPath, "missing.txt", "removed.txt"} {
				write(path, "base\n")
			}
			runGit(t, repository, "add", ".")
			runGit(t, repository, "commit", "-m", "add shared files")
			baseCommit := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))
			if scenario.incomingDeletion {
				require.NoError(t, os.Remove(filepath.Join(repository, conflictPath)))
			} else {
				write(conflictPath, "remote requirement\n")
			}
			runGit(t, repository, "commit", "--all", "-m", "publish remote requirement")
			runGit(t, repository, "push", "origin", "master")
			targetCommit := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))
			runGit(t, repository, "switch", "--detach", baseCommit)
			runGit(t, repository, "branch", "--force", "master", baseCommit)
			runGit(t, repository, "switch", "master")

			write(conflictPath, "local requirement\n")
			scenario.prepare(t, pendingWork{repository: repository, write: write})
			require.Equal(t, scenario.status, runGit(t, repository, "status", "--porcelain"))
			initialStagedPatch := runGit(t, repository, "diff", "--cached")
			initialUnstagedClean := runGit(t, repository, "diff", "--", "clean.txt")

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if scenario.incomingDeletion {
					_, _ = fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"GIX_MERGE_SELECT_THEIRS"}}]}`)
					return
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				input, err := decodeMergePlanInputForTest(body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				response := semanticMergeResponse(resolvedContent)
				if input.Phase == "review" {
					response = mergePlanApprovedForTest
					if scenario.removeUntracked {
						if err := os.Remove(filepath.Join(repository, pendingPath)); err != nil {
							http.Error(w, err.Error(), http.StatusInternalServerError)
							return
						}
					}
				}
				_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q}}]}`, response)
			}))
			t.Cleanup(server.Close)
			environment := map[string]string{
				pathEnvironmentVariableNameConstant: buildSyncMergedBranchExecutablePath(t),
				syncMergedBranchGitLogVariable:      filepath.Join(t.TempDir(), "git.log"),
				syncMergedBranchGitHubLogVariable:   filepath.Join(t.TempDir(), "gh.log"),
				syncMergedBranchNameVariable:        sourceBranch,
				syncMergedBranchMergedVariable:      "true",
			}
			if scenario.failGit != "" {
				environment[syncMergedBranchFailGitMatchVariable] = scenario.failGit
				environment[syncMergedBranchFailGitOccurrenceVariable] = "1"
				environment[syncMergedBranchFailGitStateVariable] = filepath.Join(t.TempDir(), "failure-count")
			}
			configuration := writeReportedLifecycleSemanticConfiguration(t, server.URL)
			output, err := runBinaryIntegrationCommand(t, binary, repository, environment, syncStateTransitionTimeout, []string{"--config", configuration, "--roots", repository, "sync", "master", "--stash"})

			expectedStatus := scenario.status
			if scenario.resolvedStatus != "" {
				expectedStatus = scenario.resolvedStatus
			}
			require.Equal(t, expectedStatus, runGit(t, repository, "status", "--porcelain"), output)
			require.Equal(t, initialStagedPatch, runGit(t, repository, "diff", "--cached"), output)
			require.Equal(t, initialUnstagedClean, runGit(t, repository, "diff", "--", "clean.txt"), output)
			require.Equal(t, "master\n", runGit(t, repository, "branch", "--show-current"))
			require.Empty(t, runGit(t, repository, "stash", "list"))
			if strings.Contains(scenario.status, "?? "+pendingPath) {
				require.Equal(t, pendingContents, readTextFile(t, filepath.Join(repository, pendingPath)))
			}
			if scenario.expectedRollback != "" {
				require.Error(t, err, output)
				require.Contains(t, output, scenario.expectedRollback)
				require.Contains(t, output, "SYNC_SWITCH_ROLLBACK")
				require.NotContains(t, output, "SYNCED:")
				require.Equal(t, baseCommit, strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD")))
				require.Equal(t, "local requirement\n", readTextFile(t, filepath.Join(repository, conflictPath)))
				return
			}
			require.NoError(t, err, output)
			require.Contains(t, output, "SYNCED:")
			require.Contains(t, output, "detected 1 conflicted path while restoring stash")
			require.Contains(t, output, "restoring the original Git index")
			require.Equal(t, targetCommit, strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD")))
			if scenario.incomingDeletion {
				require.Equal(t, "local requirement\n", readTextFile(t, filepath.Join(repository, conflictPath)))
				return
			}
			require.Equal(t, resolvedContent, readTextFile(t, filepath.Join(repository, conflictPath)))
			require.Equal(t, "remote requirement\n", runGit(t, repository, "show", ":"+conflictPath))
		})
	}
}
