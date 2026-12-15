package tests

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// An incomplete --stash restoration keeps the updated branch, every restored
// file, and the stash. Only the files without an accepted resolution stay unmerged.
func TestSyncIncompleteStashRestorationKeepsCompletedWork(t *testing.T) {
	t.Parallel()
	const (
		sourceBranch       = "bugfix/stash-handoff"
		unresolvedPath     = "a-unresolved.md"
		resolvedPath       = "b-resolved.md"
		fixedText          = "first rule\nsecond rule\nthird rule\nfourth rule\n"
		conflictBase       = "heading\n" + fixedText + "base\n"
		conflictIncoming   = "heading\n" + fixedText + "remote requirement\n"
		conflictLocal      = "heading\n" + fixedText + "local requirement\n"
		resolvedContent    = "heading\n" + fixedText + "remote requirement\nlocal requirement\n"
		operatorStashTitle = "operator stash"
	)
	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	for _, scenario := range []struct {
		name              string
		unresolvedLocal   string
		stageUnresolved   string
		unresolvedStatus  string
		unresolvedStages  string
		resolvedStatus    string
		resolvedWorktree  string
		incomingDeletion  bool
		providerFailure   bool
		interrupt         bool
		failGit           string
		failOccurrence    int
		expectedCause     string
		expectedRollback  bool
		unresolvedMarkers bool
	}{
		{
			name: "declined decision", unresolvedStatus: "UU", unresolvedStages: "1\n2\n3\n",
			resolvedStatus: " M", resolvedWorktree: resolvedContent,
			expectedCause: "The fixture declines the decision.", unresolvedMarkers: true,
		},
		{
			name: "partly staged unresolved file", stageUnresolved: "staged " + conflictBase, unresolvedLocal: "staged " + conflictLocal,
			unresolvedStatus: "UU", unresolvedStages: "1\n2\n3\n", resolvedStatus: " M", resolvedWorktree: resolvedContent,
			expectedCause: "The fixture declines the decision.", unresolvedMarkers: true,
		},
		{
			name: "file deleted at the destination", incomingDeletion: true,
			unresolvedStatus: "DU", unresolvedStages: "1\n3\n", resolvedStatus: " M", resolvedWorktree: resolvedContent,
			expectedCause: "requires an explicit OURS or THEIRS selection",
		},
		{
			name: "provider failure stops further requests", providerFailure: true,
			unresolvedStatus: "UU", unresolvedStages: "1\n2\n3\n", resolvedStatus: "UU",
			expectedCause: "provider request failed", unresolvedMarkers: true,
		},
		{
			name: "stash lookup failure keeps the file names", failGit: "stash list", failOccurrence: 2,
			unresolvedStatus: "UU", unresolvedStages: "1\n2\n3\n", resolvedStatus: " M", resolvedWorktree: resolvedContent,
			expectedCause: "simulated git failure", unresolvedMarkers: true,
		},
		{
			name: "cancellation rolls back", interrupt: true,
			expectedCause: "canceled", expectedRollback: true,
		},
		{
			name: "index restoration failure rolls back", failGit: "reset --quiet", failOccurrence: 1,
			expectedCause: "simulated git failure", expectedRollback: true,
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
			for _, path := range []string{unresolvedPath, resolvedPath} {
				write(path, conflictBase)
			}
			for _, path := range []string{"clean.txt", "missing.txt", "removed.txt"} {
				write(path, "base\n")
			}
			runGit(t, repository, "add", ".")
			runGit(t, repository, "commit", "-m", "add shared files")
			baseCommit := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))
			if scenario.incomingDeletion {
				runGit(t, repository, "rm", "--quiet", unresolvedPath)
			} else {
				write(unresolvedPath, conflictIncoming)
			}
			write(resolvedPath, conflictIncoming)
			runGit(t, repository, "commit", "--all", "-m", "publish remote requirement")
			runGit(t, repository, "push", "origin", "master")
			targetCommit := strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))
			runGit(t, repository, "switch", "--detach", baseCommit)
			runGit(t, repository, "branch", "--force", "master", baseCommit)
			runGit(t, repository, "switch", "master")
			write("operator.txt", "existing operator stash\n")
			runGit(t, repository, "stash", "push", "--include-untracked", "--message", operatorStashTitle)
			operatorStash := strings.TrimSpace(runGit(t, repository, "rev-parse", "refs/stash"))

			if scenario.stageUnresolved != "" {
				write(unresolvedPath, scenario.stageUnresolved)
				runGit(t, repository, "add", unresolvedPath)
			}
			unresolvedLocal := conflictLocal
			if scenario.unresolvedLocal != "" {
				unresolvedLocal = scenario.unresolvedLocal
			}
			write(unresolvedPath, unresolvedLocal)
			write(resolvedPath, conflictLocal)
			write("clean.txt", "base\nstaged\n")
			write("added.txt", "staged addition\n")
			runGit(t, repository, "add", "clean.txt", "added.txt")
			write("clean.txt", "base\nstaged\nunstaged\n")
			runGit(t, repository, "rm", "--quiet", "removed.txt")
			require.NoError(t, os.Remove(filepath.Join(repository, "missing.txt")))
			write("intent.txt", "intent requirement\n")
			runGit(t, repository, "add", "--intent-to-add", "intent.txt")
			write("pending.txt", "untracked requirement\n")
			initialStatus := runGit(t, repository, "status", "--porcelain")

			processFile := filepath.Join(t.TempDir(), "process")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if scenario.interrupt {
					// Read the request first. The server cancels its context only then.
					_, _ = io.Copy(io.Discard, r.Body)
					if err := interruptSyncProcess(processFile); err != nil {
						http.Error(w, err.Error(), http.StatusInternalServerError)
						return
					}
					<-r.Context().Done()
					return
				}
				if scenario.providerFailure {
					http.Error(w, "provider unavailable", http.StatusForbidden)
					return
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				response := "The fixture makes no selection."
				if input, inputErr := decodeMergePlanInputForTest(body); inputErr == nil {
					switch {
					case input.Path == unresolvedPath:
						response = `{"status":"unresolved","reason":"The fixture declines the decision."}`
					case input.Phase == "review":
						response = mergePlanApprovedForTest
					default:
						response = semanticMergeResponse("remote requirement\nlocal requirement\n")
					}
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q}}]}`, response)
			}))
			t.Cleanup(server.Close)
			environment := map[string]string{
				pathEnvironmentVariableNameConstant: buildSyncMergedBranchExecutablePath(t),
				syncMergedBranchGitLogVariable:      filepath.Join(t.TempDir(), "git.log"),
				syncMergedBranchGitHubLogVariable:   filepath.Join(t.TempDir(), "gh.log"),
				syncMergedBranchNameVariable:        sourceBranch,
				syncMergedBranchMergedVariable:      "true",
				"GIX_SYNC_TEST_PROCESS_FILE":        processFile,
			}
			if scenario.failGit != "" {
				environment[syncMergedBranchFailGitMatchVariable] = scenario.failGit
				environment[syncMergedBranchFailGitOccurrenceVariable] = strconv.Itoa(scenario.failOccurrence)
				environment[syncMergedBranchFailGitStateVariable] = filepath.Join(t.TempDir(), "failure-count")
			}
			arguments := []string{"--config", writeReportedLifecycleSemanticConfiguration(t, server.URL), "--roots", repository, "sync", "master", "--stash"}
			output, err := runBinaryIntegrationCommand(t, binary, repository, environment, syncStateTransitionTimeout, arguments)

			require.Error(t, err, output)
			require.Contains(t, output, scenario.expectedCause)
			require.NotContains(t, output, "SYNCED:")
			require.Equal(t, "master\n", runGit(t, repository, "branch", "--show-current"))
			require.Equal(t, "untracked requirement\n", readTextFile(t, filepath.Join(repository, "pending.txt")))
			require.Equal(t, "base\nstaged\nunstaged\n", readTextFile(t, filepath.Join(repository, "clean.txt")))
			stashes := strings.Fields(runGit(t, repository, "stash", "list", "--format=%H"))
			if scenario.expectedRollback {
				require.Contains(t, output, "SYNC_SWITCH_ROLLBACK")
				require.NotContains(t, output, "SYNC_SWITCH_HANDOFF")
				require.Equal(t, []string{operatorStash}, stashes)
				require.Equal(t, baseCommit, strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD")))
				require.Equal(t, initialStatus, runGit(t, repository, "status", "--porcelain"))
				return
			}

			require.Contains(t, output, "SYNC_SWITCH_HANDOFF")
			require.NotContains(t, output, "SYNC_SWITCH_ROLLBACK")
			require.Contains(t, output, "; unresolved conflicts remain in "+unresolvedPath)
			require.Equal(t, scenario.failGit == "", strings.Contains(output, "git stash drop stash@{0}"))
			require.Equal(t, targetCommit, strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD")))
			require.Equal(t, strings.Join([]string{
				"A  added.txt",
				"MM clean.txt",
				" A intent.txt",
				" D missing.txt",
				"D  removed.txt",
			}, "\n")+"\n", runGit(t, repository, "status", "--porcelain", "--", "added.txt", "clean.txt", "intent.txt", "missing.txt", "removed.txt"), output)
			require.Equal(t, "base\nstaged\n", runGit(t, repository, "show", ":clean.txt"))
			require.Equal(t, scenario.unresolvedStatus+" "+unresolvedPath+"\n", runGit(t, repository, "status", "--porcelain", "--", unresolvedPath), output)
			require.Equal(t, scenario.unresolvedStages, runGit(t, repository, "ls-files", "--unmerged", "--format=%(stage)", "--", unresolvedPath))
			require.Equal(t, scenario.resolvedStatus+" "+resolvedPath+"\n", runGit(t, repository, "status", "--porcelain", "--", resolvedPath), output)
			unresolvedWorktree := readTextFile(t, filepath.Join(repository, unresolvedPath))
			require.Contains(t, unresolvedWorktree, "local requirement\n")
			if scenario.unresolvedMarkers {
				require.Contains(t, unresolvedWorktree, "<<<<<<<")
				require.Contains(t, unresolvedWorktree, "remote requirement\n")
			}
			if scenario.resolvedWorktree != "" {
				require.Equal(t, scenario.resolvedWorktree, readTextFile(t, filepath.Join(repository, resolvedPath)))
				require.Equal(t, conflictIncoming, runGit(t, repository, "show", ":"+resolvedPath))
			}

			require.Len(t, stashes, 2)
			require.Equal(t, operatorStash, stashes[1])
			require.Equal(t, unresolvedLocal, runGit(t, repository, "show", stashes[0]+":"+unresolvedPath))
			require.Equal(t, conflictLocal, runGit(t, repository, "show", stashes[0]+":"+resolvedPath))
			require.Equal(t, "untracked requirement\n", runGit(t, repository, "show", stashes[0]+"^3:pending.txt"))

			handoffStatus := runGit(t, repository, "status", "--porcelain")
			retryOutput, retryErr := runBinaryIntegrationCommand(t, binary, repository, environment, syncStateTransitionTimeout, arguments)
			require.Error(t, retryErr, retryOutput)
			require.Contains(t, retryOutput, "unmerged")
			require.Equal(t, handoffStatus, runGit(t, repository, "status", "--porcelain"))
			require.Equal(t, unresolvedWorktree, readTextFile(t, filepath.Join(repository, unresolvedPath)))
			require.Equal(t, stashes, strings.Fields(runGit(t, repository, "stash", "list", "--format=%H")))
		})
	}
}

func interruptSyncProcess(processFile string) error {
	contents, err := os.ReadFile(processFile)
	if err != nil {
		return err
	}
	processID, err := strconv.Atoi(string(contents))
	if err != nil {
		return err
	}
	process, err := os.FindProcess(processID)
	if err != nil {
		return err
	}
	return process.Signal(os.Interrupt)
}

// The last restoration can follow a publication, a rejected push, or an earlier
// restoration that already resolved conflicts.
func TestSyncIncompleteStashRestorationAfterEarlierOutcome(t *testing.T) {
	t.Parallel()
	const fixedText = "heading\nfirst rule\nsecond rule\nthird rule\nfourth rule\n"
	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	for _, scenario := range []struct {
		name, target, declinedPath string
		finalBranch                string
		stacked, rejectPush        bool
		reviewedParent, rollback   bool
	}{
		{name: "rejected push", target: "qqq", declinedPath: "parent.txt", finalBranch: "qqq", rejectPush: true},
		{name: "rejected push after a resolved intermediate restoration", target: "child", declinedPath: "child.txt", finalBranch: "child", stacked: true, rejectPush: true},
		{name: "publication after a resolved intermediate restoration", target: "child", declinedPath: "child.txt", finalBranch: "child", stacked: true},
		{name: "intermediate restoration after parent publication", target: "child", declinedPath: "parent.txt", finalBranch: "parent", stacked: true},
		{name: "intermediate restoration without publication", target: "child", declinedPath: "parent.txt", stacked: true, reviewedParent: true, rollback: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fixture := newSyncFixture(t, "qqq")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				response := "fix: preserve file work"
				if input, inputErr := decodeMergePlanInputForTest(body); inputErr == nil {
					switch {
					case input.Path == scenario.declinedPath:
						response = `{"status":"unresolved","reason":"The fixture declines the decision."}`
					case input.Phase == "review":
						response = mergePlanApprovedForTest
					default:
						response = semanticMergeResponse("remote requirement\nlocal requirement\n")
					}
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q}}]}`, response)
			}))
			t.Cleanup(server.Close)
			fixture.config = writeDirtySyncMergedBranchConfiguration(t, server.URL)
			fixture.commitFile(t, "parent.txt", fixedText+"base\n")
			fixture.commitFile(t, "child.txt", fixedText+"base\n")
			runGit(t, fixture.repository, "push", "origin", "qqq")
			starting := "qqq"
			if scenario.stacked {
				starting = "parent"
				if scenario.reviewedParent {
					writeFile(t, filepath.Join(fixture.repository, "reviewed.txt"), "reviewed parent work\n")
				}
				for _, branch := range []string{"parent", "child"} {
					output, err := fixture.run(t, binary, "sync", branch)
					require.NoError(t, err, output)
				}
				fixture.commitFile(t, "child.txt", fixedText+"remote requirement\n")
				runGit(t, fixture.repository, "push", "origin", "child")
				runGit(t, fixture.repository, "switch", "parent")
			}
			upstream := filepath.Join(fixture.workspace, "upstream")
			runGitWithDir(t, "", "clone", "--branch", starting, fixture.remote, upstream)
			configureGitIdentity(t, upstream)
			writeFile(t, filepath.Join(upstream, "parent.txt"), fixedText+"remote requirement\n")
			runGit(t, upstream, "commit", "--all", "-m", "advance parent")
			runGit(t, upstream, "push", "origin", starting)
			if scenario.rejectPush {
				fixture.commitFile(t, "local.txt", "unpublished local commit\n")
				runGit(t, fixture.remote, "config", "receive.hideRefs", "refs/heads/"+starting)
			}
			startingHead := strings.TrimSpace(runGit(t, fixture.repository, "rev-parse", "HEAD"))
			for _, path := range []string{"parent.txt", "child.txt"} {
				writeFile(t, filepath.Join(fixture.repository, path), fixedText+"local requirement\n")
			}
			writeFile(t, filepath.Join(fixture.repository, "untracked.txt"), "untracked requirement\n")
			initialStatus := runGit(t, fixture.repository, "status", "--porcelain")

			output, err := fixture.run(t, binary, "sync", scenario.target, "--stash=yes")
			t.Log(output)
			require.Error(t, err, output)
			require.Contains(t, output, "The fixture declines the decision.")
			require.NotContains(t, output, "SYNCED:")
			stashes := strings.Fields(runGit(t, fixture.repository, "stash", "list", "--format=%H"))
			require.Equal(t, "untracked requirement\n", readTextFile(t, filepath.Join(fixture.repository, "untracked.txt")))
			if scenario.rollback {
				require.Contains(t, output, "SYNC_SWITCH_ROLLBACK")
				require.NotContains(t, output, "SYNC_SWITCH_HANDOFF")
				require.Empty(t, stashes)
				require.Equal(t, starting+"\n", runGit(t, fixture.repository, "branch", "--show-current"))
				require.Equal(t, startingHead, strings.TrimSpace(runGit(t, fixture.repository, "rev-parse", "HEAD")))
				require.Equal(t, initialStatus, runGit(t, fixture.repository, "status", "--porcelain"))
				return
			}
			require.Contains(t, output, "SYNC_SWITCH_HANDOFF")
			require.NotContains(t, output, "SYNC_SWITCH_ROLLBACK")
			require.Contains(t, output, "unresolved conflicts remain in "+scenario.declinedPath)
			require.Contains(t, output, "git stash drop stash@{0}")
			require.Equal(t, scenario.finalBranch+"\n", runGit(t, fixture.repository, "branch", "--show-current"))
			require.Equal(t, "UU "+scenario.declinedPath+"\n", runGit(t, fixture.repository, "status", "--porcelain", "--", scenario.declinedPath))
			for _, stash := range stashes {
				require.Equal(t, fixedText+"local requirement\n", runGit(t, fixture.repository, "show", stash+":"+scenario.declinedPath))
			}
			if scenario.rejectPush {
				require.Contains(t, output, "SYNC_PUSH_REJECTED")
				require.Len(t, stashes, 2)
			}
			if scenario.declinedPath == "parent.txt" {
				require.NotEmpty(t, stashes)
				require.Equal(t, fixedText+"local requirement\n", readTextFile(t, filepath.Join(fixture.repository, "child.txt")))
				return
			}
			require.Len(t, stashes, 2)
			// The first stash holds the earlier resolution. The second stash is the
			// only copy of the original local text.
			require.Equal(t, fixedText+"remote requirement\nlocal requirement\n", readTextFile(t, filepath.Join(fixture.repository, "parent.txt")))
			require.Equal(t, fixedText+"remote requirement\nlocal requirement\n", runGit(t, fixture.repository, "show", stashes[0]+":parent.txt"))
			require.Equal(t, fixedText+"local requirement\n", runGit(t, fixture.repository, "show", stashes[1]+":parent.txt"))
			require.Contains(t, output, "stash "+stashes[1]+" keeps the original local work")
		})
	}
}

// A failure that is not a file conflict can also stop the last restoration. The
// caller snapshot is then the only copy of text that an earlier restoration merged.
func TestSyncPublishedFailureKeepsOriginalWork(t *testing.T) {
	t.Parallel()
	const fixedText = "heading\nfirst rule\nsecond rule\nthird rule\nfourth rule\n"
	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	fixture := newSyncFixture(t, "qqq")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		response := mergePlanApprovedForTest
		if input, inputErr := decodeMergePlanInputForTest(body); inputErr == nil && input.Phase != "review" {
			response = semanticMergeResponse("remote requirement\nlocal requirement\n")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q}}]}`, response)
	}))
	t.Cleanup(server.Close)
	fixture.config = writeDirtySyncMergedBranchConfiguration(t, server.URL)
	retarget := func(target string) {
		t.Helper()
		link := filepath.Join(fixture.repository, "link")
		require.NoError(t, os.RemoveAll(link))
		require.NoError(t, os.Symlink(target, link))
	}
	retarget("README.md")
	runGit(t, fixture.repository, "add", "link")
	fixture.commitFile(t, "parent.txt", fixedText+"base\n")
	runGit(t, fixture.repository, "push", "origin", "qqq")
	for _, branch := range []string{"parent", "child"} {
		output, err := fixture.run(t, binary, "sync", branch)
		require.NoError(t, err, output)
	}
	retarget("parent.txt")
	runGit(t, fixture.repository, "commit", "--all", "-m", "select the parent file")
	runGit(t, fixture.repository, "push", "origin", "child")
	runGit(t, fixture.repository, "switch", "parent")
	upstream := filepath.Join(fixture.workspace, "upstream")
	runGitWithDir(t, "", "clone", "--branch", "parent", fixture.remote, upstream)
	configureGitIdentity(t, upstream)
	writeFile(t, filepath.Join(upstream, "parent.txt"), fixedText+"remote requirement\n")
	runGit(t, upstream, "commit", "--all", "-m", "advance parent")
	runGit(t, upstream, "push", "origin", "parent")
	writeFile(t, filepath.Join(fixture.repository, "parent.txt"), fixedText+"local requirement\n")
	retarget("missing")

	output, err := fixture.run(t, binary, "sync", "child", "--stash=yes")
	require.Error(t, err, output)
	require.Contains(t, output, "symbolic link conflict")
	require.Contains(t, output, "SYNC_SWITCH_HANDOFF strict sync published remote changes")
	stashes := strings.Fields(runGit(t, fixture.repository, "stash", "list", "--format=%H"))
	require.Len(t, stashes, 2, output)
	require.Equal(t, fixedText+"remote requirement\nlocal requirement\n", runGit(t, fixture.repository, "show", stashes[0]+":parent.txt"))
	require.Equal(t, fixedText+"local requirement\n", runGit(t, fixture.repository, "show", stashes[1]+":parent.txt"))
	require.Contains(t, output, "stash "+stashes[1]+" keeps the original local work")
}
