package tests

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	editTimeGuidePath     = "guide.md"
	editTimeIncomingDate  = "2026-12-07T16:52:00-08:00"
	editTimeIncomingUTC   = "2026-12-08T00:52:00Z"
	editTimeLocalCommit   = "2026-12-08T09:30:00Z"
	editTimeBaseGuide     = "intro\nselect **+** at the left of its footer to add three names.\noutro\n"
	editTimeIncomingGuide = "intro\nselect **Add 3 more names** above the card footer to add three names.\noutro\n"
	editTimeLocalGuide    = "intro\nselect **Add more names** at the left of its footer to add three names.\noutro\n"
	editTimeMergedGuide   = "intro\nselect **Add more names** above the card footer to add three names.\noutro\n"
	editTimeCommitMessage = "docs: relabel the batch button"
)

var editTimeLocalModification = time.Date(2026, 12, 8, 7, 56, 0, 0, time.UTC)

type editTimeChange struct {
	ID       string `json:"id"`
	Side     string `json:"side"`
	After    string `json:"after"`
	EditedAt string `json:"edited_at"`
}

// editTimeProvider answers commit-message requests with a fixed message and
// merge-plan requests with the configured decision. It records the source
// changes of every merge-plan request.
type editTimeProvider struct {
	mutex      sync.Mutex
	changes    []editTimeChange
	resolution string
}

func (provider *editTimeProvider) serve(t *testing.T) string {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			http.Error(writer, err.Error(), http.StatusBadRequest)
			return
		}
		content := editTimeCommitMessage
		if strings.Contains(string(body), "GIX_MERGE_INPUT") {
			var chat struct{ Messages []struct{ Content string } }
			if err := json.Unmarshal(body, &chat); err != nil || len(chat.Messages) == 0 {
				http.Error(writer, "invalid chat", http.StatusBadRequest)
				return
			}
			_, raw, _ := strings.Cut(chat.Messages[len(chat.Messages)-1].Content, "GIX_MERGE_INPUT\n")
			var input struct {
				Phase   string           `json:"phase"`
				Changes []editTimeChange `json:"changes"`
				Blocks  []struct{ ID string }
			}
			if err := json.Unmarshal([]byte(raw), &input); err != nil {
				http.Error(writer, err.Error(), http.StatusBadRequest)
				return
			}
			provider.mutex.Lock()
			provider.changes = append(provider.changes, input.Changes...)
			provider.mutex.Unlock()
			content = `{"status":"approved"}`
			if input.Phase != "review" {
				content = strings.ReplaceAll(provider.resolution, "BLOCK", input.Blocks[0].ID)
			}
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(writer, `{"choices":[{"message":{"role":"assistant","content":%q}}]}`, content)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func (provider *editTimeProvider) editTimes() map[string]string {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	times := map[string]string{}
	for _, change := range provider.changes {
		times[change.Side+" "+strings.TrimSpace(change.After)] = change.EditedAt
	}
	return times
}

func editTimeCombineResolution(content string) string {
	encoded, err := json.Marshal(map[string]any{"status": "resolved", "decisions": []map[string]string{{"id": "BLOCK", "action": "combine", "content": content, "reason": "The later edit decides the label; the earlier edit decides the position."}}})
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func newEditTimeSyncFixture(t *testing.T, provider *editTimeProvider) syncFixture {
	t.Helper()
	workspace := syncHomeWorkspace(t)
	fixture := syncFixture{workspace: workspace, repository: filepath.Join(workspace, "project"), remote: filepath.Join(workspace, "remote.git"), gitLog: filepath.Join(workspace, "git.log"), githubLog: filepath.Join(workspace, "gh.log")}
	writeFile(t, fixture.githubLog, "")
	createSyncGitHubBackedRepository(t, fixture.remote, fixture.repository)
	writeFile(t, filepath.Join(fixture.repository, editTimeGuidePath), editTimeBaseGuide)
	runGit(t, fixture.repository, "add", editTimeGuidePath)
	runGit(t, fixture.repository, "commit", "-m", "docs: describe the batch button")
	runGit(t, fixture.repository, "push", "-u", "origin", "master")

	upstream := filepath.Join(workspace, "upstream")
	runGitWithDir(t, "", "clone", fixture.remote, upstream)
	configureGitIdentity(t, upstream)
	writeFile(t, filepath.Join(upstream, editTimeGuidePath), editTimeIncomingGuide)
	runGit(t, upstream, "commit", "-am", "docs: move the batch button", "--date", editTimeIncomingDate)
	runGit(t, upstream, "push", "origin", "master")

	fixture.config = writeDirtySyncMergedBranchConfiguration(t, provider.serve(t))
	fixture.executablePath = buildSyncMergedBranchExecutablePath(t)
	fixture.environment = map[string]string{syncMergedBranchGitLogVariable: fixture.gitLog, syncMergedBranchGitHubLogVariable: fixture.githubLog, syncMergedBranchDefaultBranchVariable: "master", syncMergedBranchMergedVariable: "false"}
	return fixture
}

func writeLocalGuide(t *testing.T, fixture syncFixture) string {
	t.Helper()
	path := filepath.Join(fixture.repository, editTimeGuidePath)
	writeFile(t, path, editTimeLocalGuide)
	require.NoError(t, os.Chtimes(path, editTimeLocalModification, editTimeLocalModification))
	return path
}

func TestSyncDatesUncommittedWorkByFileModificationTime(t *testing.T) {
	t.Parallel()
	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	provider := &editTimeProvider{resolution: editTimeCombineResolution("select **Add more names** above the card footer to add three names.\n")}
	fixture := newEditTimeSyncFixture(t, provider)
	writeLocalGuide(t, fixture)

	output, err := fixture.run(t, binary, "sync")
	require.NoError(t, err, output)

	times := provider.editTimes()
	require.Equal(t, editTimeLocalModification.Format(time.RFC3339), times["ours select **Add more names** at the left of its footer to add three names."], output)
	require.Equal(t, editTimeIncomingUTC, times["theirs select **Add 3 more names** above the card footer to add three names."], output)
	branch := strings.TrimSpace(runGit(t, fixture.repository, "branch", "--show-current"))
	require.NotEqual(t, "master", branch)
	require.Equal(t, editTimeMergedGuide, runGit(t, fixture.remote, "show", branch+":"+editTimeGuidePath))
}

func TestSyncRollbackKeepsModificationTimesOfUncommittedWork(t *testing.T) {
	t.Parallel()
	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	provider := &editTimeProvider{resolution: `{"status":"unresolved","reason":"The fixture declines the decision."}`}
	fixture := newEditTimeSyncFixture(t, provider)
	guide := writeLocalGuide(t, fixture)
	notes := filepath.Join(fixture.repository, "notes.txt")
	writeFile(t, notes, "untracked notes\n")
	notesModification := editTimeLocalModification.Add(-time.Hour)
	require.NoError(t, os.Chtimes(notes, notesModification, notesModification))

	output, err := fixture.run(t, binary, "sync")
	require.Error(t, err, output)
	require.Contains(t, output, "unresolved merge decision")

	require.Equal(t, "master", strings.TrimSpace(runGit(t, fixture.repository, "branch", "--show-current")))
	require.Equal(t, editTimeLocalGuide, readTextFile(t, guide))
	for path, expected := range map[string]time.Time{guide: editTimeLocalModification, notes: notesModification} {
		info, statErr := os.Stat(path)
		require.NoError(t, statErr)
		require.True(t, info.ModTime().Equal(expected), "%s modified at %s, expected %s", path, info.ModTime(), expected)
	}
}

func TestSyncDatesCommittedWorkByAuthorTime(t *testing.T) {
	t.Parallel()
	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	provider := &editTimeProvider{resolution: editTimeCombineResolution("select **Add more names** above the card footer to add three names.\n")}
	fixture := newEditTimeSyncFixture(t, provider)
	writeLocalGuide(t, fixture)
	runGit(t, fixture.repository, "commit", "-am", "docs: relabel the batch button", "--date", editTimeLocalCommit)

	output, err := fixture.run(t, binary, "sync", "master")
	require.NoError(t, err, output)

	times := provider.editTimes()
	require.Equal(t, editTimeLocalCommit, times["ours select **Add more names** at the left of its footer to add three names."], output)
	require.Equal(t, editTimeIncomingUTC, times["theirs select **Add 3 more names** above the card footer to add three names."], output)
	require.Equal(t, editTimeMergedGuide, runGit(t, fixture.remote, "show", "master:"+editTimeGuidePath))
}

func TestSyncDatesStashedWorkByFileModificationTime(t *testing.T) {
	t.Parallel()
	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	provider := &editTimeProvider{resolution: editTimeCombineResolution("select **Add more names** above the card footer to add three names.\n")}
	fixture := newEditTimeSyncFixture(t, provider)
	writeLocalGuide(t, fixture)

	output, err := fixture.run(t, binary, "sync", "master", "--stash")
	require.NoError(t, err, output)

	times := provider.editTimes()
	require.Equal(t, editTimeIncomingUTC, times["ours select **Add 3 more names** above the card footer to add three names."], output)
	require.Equal(t, editTimeLocalModification.Format(time.RFC3339), times["theirs select **Add more names** at the left of its footer to add three names."], output)
	require.Equal(t, editTimeMergedGuide, readTextFile(t, filepath.Join(fixture.repository, editTimeGuidePath)))
}
