package syncflow

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/repos/shared"
)

const (
	editTimeBaseDate     = "2026-12-01T10:00:00Z"
	editTimeIncomingDate = "2026-12-07T16:52:00-08:00"
	editTimeLocalDate    = "2026-12-08T08:00:00Z"
	editTimeLaterDate    = "2026-12-09T00:00:00Z"
)

// undatedMergeChanges leaves every change undated for tests that exercise the
// decision protocol without Git history.
type undatedMergeChanges struct{}

func (undatedMergeChanges) dateChanges(context.Context, mergeConflictFile, mergeConflictDocument, int, *mergeDecisionPlan) error {
	return nil
}

type editTimeRepository struct {
	t        *testing.T
	path     string
	executor *execshell.ShellExecutor
}

func newEditTimeRepository(t *testing.T) editTimeRepository {
	t.Helper()
	executor, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
	require.NoError(t, err)
	repository := editTimeRepository{t: t, path: t.TempDir(), executor: executor}
	repository.git("", "init", "-q", "-b", "main")
	return repository
}

func (repository editTimeRepository) git(date string, arguments ...string) string {
	repository.t.Helper()
	command := exec.Command("git", append([]string{"-c", "user.name=Edit Time", "-c", "user.email=edit@example.com", "-c", "commit.gpgsign=false"}, arguments...)...)
	command.Dir = repository.path
	command.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if date != "" {
		command.Env = append(command.Env, "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
	}
	output, err := command.CombinedOutput()
	if err != nil && !(len(arguments) > 0 && (arguments[0] == "merge" || arguments[0] == "cherry-pick")) {
		repository.t.Fatalf("git %s: %v\n%s", strings.Join(arguments, " "), err, output)
	}
	return strings.TrimSpace(string(output))
}

func (repository editTimeRepository) write(name string, content string) {
	repository.t.Helper()
	path := filepath.Join(repository.path, name)
	require.NoError(repository.t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(repository.t, os.WriteFile(path, []byte(content), 0o644))
}

func (repository editTimeRepository) commit(date string, message string, files map[string]string) {
	repository.t.Helper()
	for name, content := range files {
		repository.write(name, content)
	}
	repository.git(date, "add", "-A")
	repository.git(date, "commit", "-q", "-m", message)
}

func (repository editTimeRepository) touch(name string, modified time.Time) {
	repository.t.Helper()
	require.NoError(repository.t, os.Chtimes(filepath.Join(repository.path, name), modified, modified))
}

func parseEditTime(t *testing.T, value string) string {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	require.NoError(t, err)
	return parsed.UTC().Format(time.RFC3339)
}

// datedConflictChanges merges source into the current branch and returns the
// dated changes of the first conflict region in path.
func datedConflictChanges(t *testing.T, repository editTimeRepository, evidence *mergeEditEvidence, source string, path string) (map[string]string, error) {
	t.Helper()
	repository.git("", "merge", "--no-edit", source)
	options := mergeConflictResolutionOptions{SourceReference: source, TargetBranch: "main"}
	incoming, err := mergeConflictResolutionService{executor: repository.executor, repositoryPath: repository.path}.resolveIncomingParentCommit(context.Background(), options)
	require.NoError(t, err)
	return datedRegionChanges(t, repository, evidence, options, incoming, path, 0)
}

// datedRegionChanges returns the dated changes of one conflict region of a
// conflicted path.
func datedRegionChanges(t *testing.T, repository editTimeRepository, evidence *mergeEditEvidence, options mergeConflictResolutionOptions, incoming string, path string, regionIndex int) (map[string]string, error) {
	t.Helper()
	ctx := context.Background()
	service := mergeConflictResolutionService{executor: repository.executor, repositoryPath: repository.path, editEvidence: evidence}
	dater, err := service.newChangeDater(ctx, options, incoming)
	if err != nil {
		return nil, err
	}
	file, err := service.collectConflictFile(ctx, path)
	require.NoError(t, err)
	document, err := parseMergeConflictDocument(file.WorktreeContent)
	require.NoError(t, err)
	require.Greater(t, len(document.ConflictRegions), regionIndex)
	plan, err := buildMergeDecisionPlan(ctx, document.ConflictRegions[regionIndex])
	require.NoError(t, err)
	require.NotEmpty(t, plan.Blocks)
	if err := dater.dateChanges(ctx, file, document, regionIndex, &plan); err != nil {
		return nil, err
	}
	dates := map[string]string{}
	for _, change := range plan.Changes {
		dates[change.ID+" "+strings.TrimSpace(change.After)] = change.EditedAt
	}
	for _, block := range plan.Blocks {
		for _, change := range block.Changes {
			require.Equal(t, dates[change.ID+" "+strings.TrimSpace(change.After)], change.EditedAt, "block changes carry the same edit time as the plan changes")
		}
	}
	return dates, nil
}

func TestMergeChangeDaterDatesEachChangedLineFromItsSide(t *testing.T) {
	repository := newEditTimeRepository(t)
	repository.commit(editTimeBaseDate, "base", map[string]string{"guide.md": "title\nlabel: +\nplace: footer\nother\n"})
	repository.git("", "switch", "-q", "-c", "incoming")
	repository.commit(editTimeIncomingDate, "relabel and move", map[string]string{"guide.md": "title\nlabel: Add 3 more names\nplace: above\nother\n"})
	repository.commit(editTimeLaterDate, "retitle", map[string]string{"guide.md": "TITLE\nlabel: Add 3 more names\nplace: above\nother\n"})
	repository.git("", "switch", "-q", "main")
	repository.commit(editTimeLocalDate, "relabel", map[string]string{"guide.md": "title\nlabel: Add more names\nplace: footer\nother\n"})
	evidence, err := newMergeEditEvidence(context.Background(), repository.executor, repository.path)
	require.NoError(t, err)

	dates, err := datedConflictChanges(t, repository, evidence, "incoming", "guide.md")
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"ours-1 label: Add more names":     parseEditTime(t, editTimeLocalDate),
		"theirs-1 TITLE":                   parseEditTime(t, editTimeLaterDate),
		"theirs-2 label: Add 3 more names": parseEditTime(t, editTimeIncomingDate),
		"theirs-3 place: above":            parseEditTime(t, editTimeIncomingDate),
	}, dates)
}

func TestMergeChangeDaterLocatesSplitChangesAndInsertions(t *testing.T) {
	repository := newEditTimeRepository(t)
	repository.commit(editTimeBaseDate, "base", map[string]string{"list.txt": "a\nb\nc\nd\ne\n"})
	repository.git("", "switch", "-q", "-c", "incoming")
	repository.commit(editTimeIncomingDate, "incoming", map[string]string{"list.txt": "a\nb-in\nc-in\nd\ne\n"})
	repository.git("", "switch", "-q", "main")
	repository.commit(editTimeLocalDate, "insert", map[string]string{"list.txt": "a\nX1\nX2\nb\nc\nd\ne\n"})
	repository.commit(editTimeLaterDate, "edit after insertion", map[string]string{"list.txt": "a\nX1\nX2\nb\nC-local\nd\ne\n"})
	evidence, err := newMergeEditEvidence(context.Background(), repository.executor, repository.path)
	require.NoError(t, err)

	dates, err := datedConflictChanges(t, repository, evidence, "incoming", "list.txt")
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"ours-1 X1\nX2":  parseEditTime(t, editTimeLocalDate),
		"ours-2 C-local": parseEditTime(t, editTimeLaterDate),
		"theirs-1 b-in":  parseEditTime(t, editTimeIncomingDate),
		"theirs-2 c-in":  parseEditTime(t, editTimeIncomingDate),
	}, dates)
}

func TestMergeChangeDaterUsesCapturedTimesForRegisteredWork(t *testing.T) {
	setup := func(t *testing.T) (editTimeRepository, *mergeEditEvidence, time.Time) {
		repository := newEditTimeRepository(t)
		repository.commit(editTimeBaseDate, "base", map[string]string{"guide.md": "label: +\n"})
		repository.git("", "switch", "-q", "-c", "incoming")
		repository.commit(editTimeIncomingDate, "incoming", map[string]string{"guide.md": "label: Add 3 more names\n"})
		repository.git("", "switch", "-q", "main")
		repository.write("guide.md", "label: Add more names\n")
		edited := time.Date(2026, 12, 8, 7, 56, 0, 0, time.UTC)
		repository.touch("guide.md", edited)
		evidence, err := newMergeEditEvidence(context.Background(), repository.executor, repository.path)
		require.NoError(t, err)
		require.NoError(t, evidence.captureWorktree(context.Background(), repository.executor, repository.path))
		return repository, evidence, edited
	}

	t.Run("registered work carries the file modification time", func(t *testing.T) {
		repository, evidence, edited := setup(t)
		before := repository.git("", "rev-parse", "HEAD")
		repository.git(editTimeLaterDate, "commit", "-q", "-am", "save local work")
		require.NoError(t, evidence.registerWorkCommits(context.Background(), repository.executor, repository.path, "HEAD", before))
		dates, err := datedConflictChanges(t, repository, evidence, "incoming", "guide.md")
		require.NoError(t, err)
		require.Equal(t, edited.Format(time.RFC3339), dates["ours-1 label: Add more names"])
		require.Equal(t, parseEditTime(t, editTimeIncomingDate), dates["theirs-1 label: Add 3 more names"], "%v", dates)
	})

	t.Run("registered work that differs from the captured file is undated", func(t *testing.T) {
		repository, evidence, _ := setup(t)
		before := repository.git("", "rev-parse", "HEAD")
		repository.write("guide.md", "label: Add more names now\n")
		repository.git(editTimeLaterDate, "commit", "-q", "-am", "save changed work")
		require.NoError(t, evidence.registerWorkCommits(context.Background(), repository.executor, repository.path, "HEAD", before))
		dates, err := datedConflictChanges(t, repository, evidence, "incoming", "guide.md")
		require.NoError(t, err)
		require.Empty(t, dates["ours-1 label: Add more names now"])
		require.Equal(t, parseEditTime(t, editTimeIncomingDate), dates["theirs-1 label: Add 3 more names"], "%v", dates)
	})

	t.Run("an unregistered commit created during sync stops dating", func(t *testing.T) {
		repository, evidence, _ := setup(t)
		repository.git(editTimeLaterDate, "commit", "-q", "-am", "unregistered work")
		_, err := datedConflictChanges(t, repository, evidence, "incoming", "guide.md")
		require.ErrorContains(t, err, "not registered as uncommitted work")
	})
}

func TestMergeChangeDaterLeavesUnestablishedTimesEmpty(t *testing.T) {
	t.Run("merge resolution lines are undated", func(t *testing.T) {
		repository := newEditTimeRepository(t)
		repository.commit(editTimeBaseDate, "base", map[string]string{"guide.md": "label: +\n"})
		base := repository.git("", "rev-parse", "HEAD")
		repository.git("", "switch", "-q", "-c", "side")
		repository.commit(editTimeLocalDate, "side", map[string]string{"guide.md": "label: side\n"})
		repository.git("", "switch", "-q", "main")
		repository.commit(editTimeLocalDate, "main", map[string]string{"guide.md": "label: main\n"})
		repository.git("", "merge", "-q", "side")
		repository.write("guide.md", "label: resolved\n")
		repository.git(editTimeLaterDate, "commit", "-q", "-am", "resolve")
		repository.git("", "switch", "-q", "-c", "incoming", base)
		repository.commit(editTimeIncomingDate, "incoming", map[string]string{"guide.md": "label: Add 3 more names\n"})
		repository.git("", "switch", "-q", "main")
		evidence, err := newMergeEditEvidence(context.Background(), repository.executor, repository.path)
		require.NoError(t, err)
		dates, err := datedConflictChanges(t, repository, evidence, "incoming", "guide.md")
		require.NoError(t, err)
		require.Empty(t, dates["ours-1 label: resolved"])
		require.Equal(t, parseEditTime(t, editTimeIncomingDate), dates["theirs-1 label: Add 3 more names"], "%v", dates)
	})

	t.Run("a deletion from one commit carries that commit time", func(t *testing.T) {
		repository := newEditTimeRepository(t)
		repository.commit(editTimeBaseDate, "base", map[string]string{"guide.md": "keep\nremove one\nremove two\nend\n"})
		repository.git("", "switch", "-q", "-c", "incoming")
		repository.commit(editTimeIncomingDate, "incoming", map[string]string{"guide.md": "keep\nremove one edited\nremove two\nend\n"})
		repository.git("", "switch", "-q", "main")
		repository.commit(editTimeLocalDate, "delete", map[string]string{"guide.md": "keep\nend\n"})
		evidence, err := newMergeEditEvidence(context.Background(), repository.executor, repository.path)
		require.NoError(t, err)
		dates, err := datedConflictChanges(t, repository, evidence, "incoming", "guide.md")
		require.NoError(t, err)
		require.Equal(t, parseEditTime(t, editTimeLocalDate), dates["ours-1 "])
	})

	t.Run("a deletion among several commits is undated", func(t *testing.T) {
		repository := newEditTimeRepository(t)
		repository.commit(editTimeBaseDate, "base", map[string]string{"guide.md": "keep\nremove one\nremove two\nend\nlast\n"})
		repository.git("", "switch", "-q", "-c", "incoming")
		repository.commit(editTimeIncomingDate, "incoming", map[string]string{"guide.md": "keep\nremove one edited\nremove two\nend\nlast\n"})
		repository.git("", "switch", "-q", "main")
		repository.commit(editTimeLocalDate, "delete", map[string]string{"guide.md": "keep\nend\nlast\n"})
		repository.commit(editTimeLaterDate, "edit elsewhere", map[string]string{"guide.md": "keep\nend\nlast changed\n"})
		evidence, err := newMergeEditEvidence(context.Background(), repository.executor, repository.path)
		require.NoError(t, err)
		dates, err := datedConflictChanges(t, repository, evidence, "incoming", "guide.md")
		require.NoError(t, err)
		require.Empty(t, dates["ours-1 "])
		require.Equal(t, parseEditTime(t, editTimeIncomingDate), dates["theirs-1 remove one edited"])
	})
}

func TestMergeChangeDaterRejectsStagesThatDifferFromTheirTip(t *testing.T) {
	repository := newEditTimeRepository(t)
	repository.commit(editTimeBaseDate, "base", map[string]string{"guide.md": "label: +\n"})
	repository.git("", "switch", "-q", "-c", "incoming")
	repository.commit(editTimeIncomingDate, "incoming", map[string]string{"guide.md": "label: Add 3 more names\n"})
	repository.git("", "switch", "-q", "main")
	repository.commit(editTimeLocalDate, "local", map[string]string{"guide.md": "label: Add more names\n"})
	evidence, err := newMergeEditEvidence(context.Background(), repository.executor, repository.path)
	require.NoError(t, err)
	repository.git("", "merge", "--no-edit", "incoming")
	ctx := context.Background()
	var reports []string
	service := mergeConflictResolutionService{executor: repository.executor, repositoryPath: repository.path, editEvidence: evidence,
		reporter: func(_ shared.EventLevel, _ string, message string, _ map[string]string) {
			reports = append(reports, message)
		}}
	options := mergeConflictResolutionOptions{SourceReference: "incoming", TargetBranch: "main"}
	incoming, err := service.resolveIncomingParentCommit(ctx, options)
	require.NoError(t, err)
	dater, err := service.newChangeDater(ctx, options, incoming)
	require.NoError(t, err)
	file, err := service.collectConflictFile(ctx, "guide.md")
	require.NoError(t, err)
	file.Theirs = "label: Add 3 more names renumbered\n"
	document := mergeConflictDocument{NonConflictingRegions: []string{"", ""}, ConflictRegions: []mergeConflictRegion{{Base: "label: +\n", BasePresent: true, Ours: "label: Add more names\n", Theirs: file.Theirs}}}
	plan, err := buildMergeDecisionPlan(ctx, document.ConflictRegions[0])
	require.NoError(t, err)
	require.NoError(t, dater.dateChanges(ctx, file, document, 0, &plan))
	for _, change := range plan.Changes {
		if change.Side == mergeSideTheirs {
			require.Empty(t, change.EditedAt)
		} else {
			require.Equal(t, parseEditTime(t, editTimeLocalDate), change.EditedAt)
		}
	}
	require.Contains(t, strings.Join(reports, "\n"), "guide.md theirs: the conflict stage differs from")
}

func TestMergeEditEvidenceRestoresTimesOfUnchangedFiles(t *testing.T) {
	repository := newEditTimeRepository(t)
	repository.commit(editTimeBaseDate, "base", map[string]string{"kept.txt": "base\n", "changed.txt": "base\n", "deleted.txt": "base\n"})
	repository.write("kept.txt", "local\n")
	repository.write("changed.txt", "local\n")
	repository.write("new.txt", "untracked\n")
	require.NoError(t, os.Remove(filepath.Join(repository.path, "deleted.txt")))
	require.NoError(t, os.Symlink("kept.txt", filepath.Join(repository.path, "link.txt")))
	edited := time.Date(2026, 12, 8, 7, 56, 0, 0, time.UTC)
	for _, name := range []string{"kept.txt", "changed.txt", "new.txt"} {
		repository.touch(name, edited)
	}
	ctx := context.Background()
	evidence, err := newMergeEditEvidence(ctx, repository.executor, repository.path)
	require.NoError(t, err)
	require.NoError(t, evidence.captureWorktree(ctx, repository.executor, repository.path))

	repository.write("kept.txt", "local\n")
	repository.write("new.txt", "untracked\n")
	repository.write("changed.txt", "edited during sync\n")
	require.NoError(t, evidence.restoreWorktreeTimes(ctx, repository.executor, repository.path))

	for name, restored := range map[string]bool{"kept.txt": true, "new.txt": true, "changed.txt": false} {
		info, err := os.Lstat(filepath.Join(repository.path, name))
		require.NoError(t, err)
		require.Equal(t, restored, info.ModTime().Equal(edited), name)
	}
	linkInfo, err := os.Lstat(filepath.Join(repository.path, "link.txt"))
	require.NoError(t, err)
	require.NotZero(t, linkInfo.Mode()&os.ModeSymlink)
}

func TestMergeChangeDaterDatesLaterConflictRegionsFromTheirOwnLines(t *testing.T) {
	repository := newEditTimeRepository(t)
	padding := "ctx a\nctx b\nctx c\nctx d\nctx e\n"
	repository.commit(editTimeBaseDate, "base", map[string]string{"guide.md": "top: +\n" + padding + "label: +\n"})
	repository.git("", "switch", "-q", "-c", "incoming")
	repository.commit(editTimeIncomingDate, "incoming top", map[string]string{"guide.md": "top: one\ntop: two\ntop: three\n" + padding + "label: +\n"})
	repository.commit(editTimeLaterDate, "incoming label", map[string]string{"guide.md": "top: one\ntop: two\ntop: three\n" + padding + "label: Add 3 more names\n"})
	repository.git("", "switch", "-q", "main")
	repository.commit(editTimeLocalDate, "local top", map[string]string{"guide.md": "top: local\n" + padding + "label: +\n"})
	repository.commit(editTimeIncomingDate, "local label", map[string]string{"guide.md": "top: local\n" + padding + "label: Add more names\n"})
	evidence, err := newMergeEditEvidence(context.Background(), repository.executor, repository.path)
	require.NoError(t, err)
	repository.git("", "merge", "--no-edit", "incoming")
	options := mergeConflictResolutionOptions{SourceReference: "incoming", TargetBranch: "main"}
	incoming := repository.git("", "rev-parse", "incoming")

	dates, err := datedRegionChanges(t, repository, evidence, options, incoming, "guide.md", 1)
	require.NoError(t, err)
	require.Equal(t, parseEditTime(t, editTimeIncomingDate), dates["ours-1 label: Add more names"])
	require.Equal(t, parseEditTime(t, editTimeLaterDate), dates["theirs-1 label: Add 3 more names"])
}

func TestMergeChangeDaterLeavesHistoryOutsideTheSideUndated(t *testing.T) {
	t.Run("a stash base outside the target history", func(t *testing.T) {
		repository := newEditTimeRepository(t)
		padding := "ctx a\nctx b\nctx c\nctx d\nctx e\n"
		repository.commit(editTimeBaseDate, "base", map[string]string{"guide.md": "label: orig\n" + padding + "footer: a\n"})
		repository.git("", "switch", "-q", "-c", "feature")
		repository.commit(editTimeIncomingDate, "feature label", map[string]string{"guide.md": "label: feature\n" + padding + "footer: a\n"})
		repository.commit(editTimeLocalDate, "stashed work", map[string]string{"guide.md": "label: Add more names\n" + padding + "footer: a\n"})
		stash := repository.git("", "rev-parse", "HEAD")
		repository.git("", "switch", "-q", "main")
		repository.commit(editTimeLaterDate, "footer", map[string]string{"guide.md": "label: orig\n" + padding + "footer: b\n"})
		evidence, err := newMergeEditEvidence(context.Background(), repository.executor, repository.path)
		require.NoError(t, err)
		repository.git("", "cherry-pick", "--no-commit", stash)

		dates, err := datedRegionChanges(t, repository, evidence, mergeConflictResolutionOptions{Completion: mergeConflictCompletionPreserveIndex}, stash, "guide.md", 0)
		require.NoError(t, err)
		require.Empty(t, dates["ours-1 label: orig"])
		require.Equal(t, parseEditTime(t, editTimeLocalDate), dates["theirs-1 label: Add more names"])
	})

	t.Run("a renamed path keeps the time of the edit before the rename", func(t *testing.T) {
		repository := newEditTimeRepository(t)
		body := "body a\nbody b\nbody c\nbody d\nbody e\n"
		repository.commit(editTimeBaseDate, "base", map[string]string{"old.md": "label: +\n" + body})
		repository.git("", "switch", "-q", "-c", "incoming")
		repository.commit(editTimeIncomingDate, "incoming label", map[string]string{"old.md": "label: Add 3 more names\n" + body})
		repository.git(editTimeLaterDate, "mv", "old.md", "guide.md")
		repository.git(editTimeLaterDate, "commit", "-q", "-m", "incoming rename")
		repository.git("", "switch", "-q", "main")
		repository.commit(editTimeLocalDate, "local label", map[string]string{"old.md": "label: Add more names\n" + body})
		evidence, err := newMergeEditEvidence(context.Background(), repository.executor, repository.path)
		require.NoError(t, err)

		dates, err := datedConflictChanges(t, repository, evidence, "incoming", "guide.md")
		require.NoError(t, err)
		require.Equal(t, parseEditTime(t, editTimeIncomingDate), dates["theirs-1 label: Add 3 more names"])
		require.Empty(t, dates["ours-1 label: Add more names"])
	})

	t.Run("a change whose lines have different times", func(t *testing.T) {
		repository := newEditTimeRepository(t)
		repository.commit(editTimeBaseDate, "base", map[string]string{"guide.md": "label: +\nfooter\n"})
		repository.git("", "switch", "-q", "-c", "incoming")
		repository.commit(editTimeIncomingDate, "incoming label", map[string]string{"guide.md": "label: Add 3 more names\nfooter\n"})
		repository.commit(editTimeLaterDate, "incoming move", map[string]string{"guide.md": "label: Add 3 more names\nmoved\nfooter moved\n"})
		repository.git("", "switch", "-q", "main")
		repository.commit(editTimeLocalDate, "local label", map[string]string{"guide.md": "label: Add more names\nfooter\n"})
		evidence, err := newMergeEditEvidence(context.Background(), repository.executor, repository.path)
		require.NoError(t, err)

		dates, err := datedConflictChanges(t, repository, evidence, "incoming", "guide.md")
		require.NoError(t, err)
		require.Empty(t, dates["theirs-1 label: Add 3 more names\nmoved\nfooter moved"])
		require.Equal(t, parseEditTime(t, editTimeLocalDate), dates["ours-1 label: Add more names"])
	})
}

func TestMergeEditEvidenceCapturesPathsThatGitQuotes(t *testing.T) {
	repository := newEditTimeRepository(t)
	repository.commit(editTimeBaseDate, "base", map[string]string{"plain.txt": "base\n"})
	names := []string{"\"quoted.txt", "line\nbreak.txt", "tab\tand\\slash.txt", "trailing\r", "plain.txt"}
	for _, name := range names {
		repository.write(name, strconv.Quote(name)+"\n")
	}
	ctx := context.Background()
	evidence, err := newMergeEditEvidence(ctx, repository.executor, repository.path)
	require.NoError(t, err)
	require.NoError(t, evidence.captureWorktree(ctx, repository.executor, repository.path))

	files, captured := evidence.worktreeFiles(repository.path)
	require.True(t, captured)
	require.Len(t, files, len(names))
	for _, name := range names {
		command := exec.Command("git", "hash-object", "--stdin")
		command.Dir = repository.path
		command.Stdin = strings.NewReader(strconv.Quote(name) + "\n")
		blob, hashErr := command.Output()
		require.NoError(t, hashErr)
		require.Equal(t, strings.TrimSpace(string(blob)), files[name].WorktreeBlob, name)
	}
}
