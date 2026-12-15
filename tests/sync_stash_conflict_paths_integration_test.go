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

// Special path types must not lose pending work during a --stash restoration.
func TestSyncStashConflictPaths(t *testing.T) {
	t.Parallel()
	const (
		selectTheirs      = "GIX_MERGE_SELECT_THEIRS"
		noSelection       = "The fixture makes no selection."
		declinedDecision  = `{"status":"unresolved","reason":"The fixture declines the decision."}`
		submoduleRequest  = `{"status":"needs_context","reason":"Read the dependency.","paths":["dependency"]}`
		firstHeading      = "Guide\n=======\nfirst line\n"
		markerExample     = "Guide\n<<<<<<< ours\nfirst choice\n=======\nsecond choice\n>>>>>>> theirs\nlast line\n"
		conflictBase      = "heading\nbase\n"
		conflictIncoming  = "heading\nremote requirement\n"
		conflictLocal     = "heading\nlocal requirement\n"
		untrackedContents = "untracked requirement\n"
	)
	type repositoryEdit func(t *testing.T, repository string)
	write := func(path, contents string) repositoryEdit {
		return func(t *testing.T, repository string) {
			t.Helper()
			absolute := filepath.Join(repository, path)
			require.NoError(t, os.MkdirAll(filepath.Dir(absolute), 0o755))
			require.NoError(t, os.WriteFile(absolute, []byte(contents), 0o644))
		}
	}
	link := func(path, target string) repositoryEdit {
		return func(t *testing.T, repository string) {
			t.Helper()
			absolute := filepath.Join(repository, path)
			require.NoError(t, os.RemoveAll(absolute))
			require.NoError(t, os.Symlink(target, absolute))
		}
	}
	remove := func(path string) repositoryEdit {
		return func(t *testing.T, repository string) {
			t.Helper()
			require.NoError(t, os.Remove(filepath.Join(repository, path)))
		}
	}
	git := func(arguments ...string) repositoryEdit {
		return func(t *testing.T, repository string) {
			t.Helper()
			runGit(t, repository, arguments...)
		}
	}
	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	for _, scenario := range []struct {
		name                  string
		base, incoming, local []repositoryEdit
		responses             map[string]string
		selection             string
		outcome               string
		cause                 string
		absent                string
		status                string
		contents              map[string]string
	}{
		{
			name:      "tracked symbolic link with a selected source",
			base:      []repositoryEdit{write("first.txt", "first\n"), write("second.txt", "second\n"), write("third.txt", "third\n"), link("link", "first.txt")},
			incoming:  []repositoryEdit{link("link", "second.txt")},
			local:     []repositoryEdit{link("link", "third.txt")},
			selection: selectTheirs, outcome: "SYNC_SWITCH_ROLLBACK", cause: "symbolic link conflict",
			contents: map[string]string{"first.txt": "first\n", "second.txt": "second\n", "third.txt": "third\n", "link": "third\n"},
		},
		{
			name:      "staged addition in a renamed directory",
			base:      []repositoryEdit{write("old/one.txt", "one\n"), write("old/two.txt", "two\n")},
			incoming:  []repositoryEdit{git("mv", "old", "new")},
			local:     []repositoryEdit{write("old/added.txt", "local addition\n"), git("add", "old/added.txt")},
			selection: noSelection, outcome: "SYNC_SWITCH_ROLLBACK", cause: "linked paths",
			status:   "A  old/added.txt\n",
			contents: map[string]string{"old/added.txt": "local addition\n"},
		},
		{
			name:      "deleted file with a heading underline",
			base:      []repositoryEdit{write("guide.md", firstHeading)},
			incoming:  []repositoryEdit{git("rm", "--quiet", "guide.md")},
			local:     []repositoryEdit{write("guide.md", firstHeading+"local line\n")},
			selection: noSelection, outcome: "SYNC_SWITCH_HANDOFF", cause: "guide.md",
			status:   "DU guide.md\n",
			contents: map[string]string{"guide.md": firstHeading + "local line\n"},
		},
		{
			name:      "deleted file with a conflict marker example",
			base:      []repositoryEdit{write("guide.md", markerExample)},
			incoming:  []repositoryEdit{git("rm", "--quiet", "guide.md")},
			local:     []repositoryEdit{write("guide.md", markerExample+"local line\n")},
			selection: selectTheirs, outcome: "SYNCED:",
			status:   "?? guide.md\n",
			contents: map[string]string{"guide.md": markerExample + "local line\n"},
		},
		{
			name:      "conflict marker example in both sources",
			base:      []repositoryEdit{write("guide.md", markerExample+"first rule\nsecond rule\nthird rule\nbase\n")},
			incoming:  []repositoryEdit{write("guide.md", markerExample+"first rule\nsecond rule\nthird rule\nremote requirement\n")},
			local:     []repositoryEdit{write("guide.md", markerExample+"first rule\nsecond rule\nthird rule\nlocal requirement\n")},
			responses: map[string]string{"guide.md": semanticMergeResponse("remote requirement\nlocal requirement\n")},
			outcome:   "SYNC_SWITCH_HANDOFF", cause: "source text of guide.md contains a conflict marker",
			status:   "UU guide.md\n",
			contents: map[string]string{"guide.md": markerExample + "first rule\nsecond rule\nthird rule\n<<<<<<< ours\nremote requirement\n||||||| base\nbase\n=======\nlocal requirement\n>>>>>>> theirs\n"},
		},
		{
			name:      "whitespace from both sources in one file",
			base:      []repositoryEdit{write("guide.md", conflictBase), write("clean.md", "top\nfirst\nsecond\nthird\nfourth\nbottom\n")},
			incoming:  []repositoryEdit{write("guide.md", conflictIncoming), write("clean.md", "remote top  \nfirst\nsecond\nthird\nfourth\nbottom\n")},
			local:     []repositoryEdit{write("guide.md", conflictLocal), write("clean.md", "top\nfirst\nsecond\nthird\nfourth\nlocal bottom  \n")},
			responses: map[string]string{"guide.md": semanticMergeResponse("remote requirement\nlocal requirement\n")},
			outcome:   "SYNCED:",
			status:    " M clean.md\n M guide.md\n",
			contents:  map[string]string{"clean.md": "remote top  \nfirst\nsecond\nthird\nfourth\nlocal bottom  \n"},
		},
		{
			name:      "JSON file with comments in both sources",
			base:      []repositoryEdit{write("tsconfig.json", "{\n  // Keep strict checks.\n  \"target\": \"base\"\n}\n")},
			incoming:  []repositoryEdit{write("tsconfig.json", "{\n  // Keep strict checks.\n  \"target\": \"remote\"\n}\n")},
			local:     []repositoryEdit{write("tsconfig.json", "{\n  // Keep strict checks.\n  \"target\": \"local\"\n}\n")},
			responses: map[string]string{"tsconfig.json": semanticMergeResponse("  \"target\": \"combined\"\n")},
			outcome:   "SYNCED:",
			status:    " M tsconfig.json\n",
			contents:  map[string]string{"tsconfig.json": "{\n  // Keep strict checks.\n  \"target\": \"combined\"\n}\n"},
		},
		{
			name:      "whitespace that the resolution adds",
			base:      []repositoryEdit{write("guide.md", conflictBase)},
			incoming:  []repositoryEdit{write("guide.md", conflictIncoming)},
			local:     []repositoryEdit{write("guide.md", conflictLocal)},
			responses: map[string]string{"guide.md": semanticMergeResponse("combined requirement  \n")},
			outcome:   "SYNC_SWITCH_ROLLBACK", cause: "trailing whitespace",
			contents: map[string]string{"guide.md": conflictLocal},
		},
		{
			name:      "unresolved issue tracker with an identifier collision",
			base:      []repositoryEdit{write("ISSUES.md", "# ISSUES\n\n## BugFixes\n\n- [ ] [B100] (P1) Shared record.\n")},
			incoming:  []repositoryEdit{write("ISSUES.md", "# ISSUES\n\n## BugFixes\n\n- [x] [B100] (P1) Remote state of the record.\n\n- [ ] [B200] (P1) Remote record.\n")},
			local:     []repositoryEdit{write("ISSUES.md", "# ISSUES\n\n## BugFixes\n\n- [x] [B100] (P1) Local state of the record.\n\n- [ ] [B200] (P1) Local record.\n")},
			responses: map[string]string{"ISSUES.md": declinedDecision},
			outcome:   "SYNC_SWITCH_HANDOFF", cause: "The fixture declines the decision.", absent: "renumbered",
			status: "UU ISSUES.md\n",
		},
		{
			name:     "whitespace in a file that another path selects as a pattern",
			base:     []repositoryEdit{write("[id].md", conflictBase), write("i.md", "base\n")},
			incoming: []repositoryEdit{write("[id].md", "heading\nremote requirement  \n")},
			local:    []repositoryEdit{write("[id].md", conflictLocal), write("i.md", "base\nlocal requirement  \n")},
			responses: map[string]string{
				"[id].md": semanticMergeResponse("remote requirement  \nlocal requirement\n"),
			},
			outcome:  "SYNCED:",
			status:   " M [id].md\n M i.md\n",
			contents: map[string]string{"[id].md": "heading\nremote requirement  \nlocal requirement\n", "i.md": "base\nlocal requirement  \n"},
		},
		{
			name:      "deletion of a path that is also a pattern",
			base:      []repositoryEdit{write("[id].tsx", "base\n"), write("i.tsx", "base\n")},
			incoming:  []repositoryEdit{write("[id].tsx", "remote requirement\n")},
			local:     []repositoryEdit{remove("[id].tsx"), write("i.tsx", "local requirement\n")},
			selection: selectTheirs, outcome: "SYNCED:",
			status:   " D [id].tsx\n M i.tsx\n",
			contents: map[string]string{"i.tsx": "local requirement\n"},
		},
		{
			name:     "unresolved file that another path selects as a pattern",
			base:     []repositoryEdit{write("[id].md", conflictBase), write("i.md", conflictBase)},
			incoming: []repositoryEdit{write("[id].md", conflictIncoming), write("i.md", conflictIncoming)},
			local:    []repositoryEdit{write("[id].md", conflictLocal), write("i.md", conflictLocal)},
			responses: map[string]string{
				"[id].md": semanticMergeResponse("remote requirement\nlocal requirement\n"),
				"i.md":    declinedDecision,
			},
			outcome: "SYNC_SWITCH_HANDOFF", cause: "The fixture declines the decision.",
			status:   " M [id].md\nUU i.md\n",
			contents: map[string]string{"[id].md": "heading\nremote requirement\nlocal requirement\n"},
		},
		{
			name: "request for a submodule",
			base: []repositoryEdit{write("guide.md", conflictBase), func(t *testing.T, repository string) {
				t.Helper()
				dependency := filepath.Join(repository, "dependency")
				runGitWithDir(t, "", "init", "--quiet", dependency)
				configureGitIdentity(t, dependency)
				runGit(t, dependency, "commit", "--allow-empty", "-m", "dependency")
			}},
			incoming:  []repositoryEdit{write("guide.md", conflictIncoming)},
			local:     []repositoryEdit{write("guide.md", conflictLocal)},
			responses: map[string]string{"guide.md": submoduleRequest},
			outcome:   "SYNC_SWITCH_HANDOFF", cause: "related path is not a Git blob",
			status: "UU guide.md\n",
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fixture := newSyncFixture(t, "qqq")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				response := scenario.selection
				if input, inputErr := decodeMergePlanInputForTest(body); inputErr == nil {
					response = scenario.responses[input.Path]
					if input.Phase == "review" {
						response = mergePlanApprovedForTest
					}
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q}}]}`, response)
			}))
			t.Cleanup(server.Close)
			fixture.config = writeDirtySyncMergedBranchConfiguration(t, server.URL)
			apply := func(edits []repositoryEdit, message string) {
				t.Helper()
				for _, edit := range edits {
					edit(t, fixture.repository)
				}
				if message != "" {
					runGit(t, fixture.repository, "add", "--all")
					runGit(t, fixture.repository, "commit", "-m", message)
				}
			}
			apply(scenario.base, "add shared files")
			baseCommit := strings.TrimSpace(runGit(t, fixture.repository, "rev-parse", "HEAD"))
			apply(scenario.incoming, "publish remote requirement")
			runGit(t, fixture.repository, "push", "origin", "qqq")
			incomingCommit := strings.TrimSpace(runGit(t, fixture.repository, "rev-parse", "HEAD"))
			runGit(t, fixture.repository, "switch", "--detach", baseCommit)
			runGit(t, fixture.repository, "branch", "--force", "qqq", baseCommit)
			runGit(t, fixture.repository, "switch", "qqq")
			runGit(t, fixture.repository, "branch", "--set-upstream-to", "origin/qqq")
			apply(scenario.local, "")
			writeFile(t, filepath.Join(fixture.repository, "untracked.txt"), untrackedContents)
			initialStatus := runGit(t, fixture.repository, "status", "--porcelain")

			output, err := fixture.run(t, binary, "sync", "qqq", "--stash=yes")
			t.Log(output)
			require.Contains(t, output, scenario.outcome)
			require.Contains(t, output, scenario.cause)
			if scenario.absent != "" {
				require.NotContains(t, output, scenario.absent)
			}
			head := strings.TrimSpace(runGit(t, fixture.repository, "rev-parse", "HEAD"))
			status := runGit(t, fixture.repository, "status", "--porcelain")
			stashCount := strings.Count(runGit(t, fixture.repository, "stash", "list"), "\n")
			switch scenario.outcome {
			case "SYNC_SWITCH_ROLLBACK":
				require.Error(t, err, output)
				require.Equal(t, baseCommit, head)
				require.Equal(t, initialStatus, status)
				require.Zero(t, stashCount)
			case "SYNC_SWITCH_HANDOFF":
				require.Error(t, err, output)
				require.Equal(t, incomingCommit, head)
				require.Equal(t, scenario.status+"?? untracked.txt\n", status)
				require.Equal(t, 1, stashCount)
			default:
				require.NoError(t, err, output)
				require.Equal(t, incomingCommit, head)
				require.Equal(t, scenario.status+"?? untracked.txt\n", status)
				require.Zero(t, stashCount)
			}
			require.Equal(t, untrackedContents, readTextFile(t, filepath.Join(fixture.repository, "untracked.txt")))
			for path, contents := range scenario.contents {
				require.Equal(t, contents, readTextFile(t, filepath.Join(fixture.repository, path)), path)
			}
		})
	}
}

func TestSyncMergeKeepsSpecialConflictPaths(t *testing.T) {
	t.Parallel()
	const markerExample = "Guide\n<<<<<<< ours\nfirst choice\n=======\nsecond choice\n>>>>>>> theirs\nlast line\n"
	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	newFixture := func(t *testing.T, selection string) syncFixture {
		t.Helper()
		fixture := newSyncFixture(t, "qqq")
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q}}]}`, selection)
		}))
		t.Cleanup(server.Close)
		fixture.config = writeDirtySyncMergedBranchConfiguration(t, server.URL)
		return fixture
	}
	commitAll := func(t *testing.T, repository, message string) string {
		t.Helper()
		runGit(t, repository, "add", "--all")
		runGit(t, repository, "commit", "-m", message)
		return strings.TrimSpace(runGit(t, repository, "rev-parse", "HEAD"))
	}
	publishIncoming := func(t *testing.T, fixture syncFixture, edit func(upstream string)) string {
		t.Helper()
		runGit(t, fixture.repository, "push", "origin", "qqq")
		upstream := filepath.Join(fixture.workspace, "upstream")
		runGitWithDir(t, "", "clone", fixture.remote, upstream)
		configureGitIdentity(t, upstream)
		edit(upstream)
		commit := commitAll(t, upstream, "publish remote requirement")
		runGit(t, upstream, "push", "origin", "qqq")
		return commit
	}

	testSymbolicLink := func(t *testing.T, diskName string) {
		fixture := newFixture(t, "GIX_MERGE_SELECT_THEIRS")
		linkPath := filepath.Join(fixture.repository, "link")
		retarget := func(path, target string) {
			t.Helper()
			require.NoError(t, os.RemoveAll(path))
			require.NoError(t, os.Symlink(target, path))
		}
		for _, name := range []string{"first.txt", "second.txt", "third.txt"} {
			writeFile(t, filepath.Join(fixture.repository, name), name+"\n")
		}
		retarget(linkPath, "first.txt")
		commitAll(t, fixture.repository, "add shared files")
		incoming := publishIncoming(t, fixture, func(upstream string) { retarget(filepath.Join(upstream, "link"), "second.txt") })
		retarget(linkPath, "third.txt")
		local := commitAll(t, fixture.repository, "select the third file")
		require.NoError(t, os.Rename(linkPath, filepath.Join(fixture.repository, diskName)))
		if _, err := os.Lstat(linkPath); os.IsNotExist(err) {
			t.Skip("the file system distinguishes uppercase and lowercase names")
		}

		output, err := fixture.run(t, binary, "sync", "qqq")
		require.Error(t, err, output)
		require.Contains(t, output, "AI_MERGE_ROLLBACK")
		require.Contains(t, output, "symbolic link conflict")
		require.Equal(t, local, strings.TrimSpace(runGit(t, fixture.repository, "rev-parse", "HEAD")))
		require.Equal(t, incoming, strings.TrimSpace(runGit(t, fixture.remote, "rev-parse", "qqq")))
		require.Empty(t, runGit(t, fixture.repository, "status", "--porcelain"))
		target, err := os.Readlink(linkPath)
		require.NoError(t, err)
		require.Equal(t, "third.txt", target)
		for _, name := range []string{"first.txt", "second.txt", "third.txt"} {
			require.Equal(t, name+"\n", readTextFile(t, filepath.Join(fixture.repository, name)))
		}
	}
	t.Run("symbolic link", func(t *testing.T) { testSymbolicLink(t, "link") })
	t.Run("symbolic link with another name on disk", func(t *testing.T) { testSymbolicLink(t, "Link") })

	t.Run("deleted file with a conflict marker example", func(t *testing.T) {
		fixture := newFixture(t, "GIX_MERGE_SELECT_OURS")
		guidePath := filepath.Join(fixture.repository, "guide.md")
		writeFile(t, guidePath, markerExample)
		commitAll(t, fixture.repository, "add shared files")
		publishIncoming(t, fixture, func(upstream string) { require.NoError(t, os.Remove(filepath.Join(upstream, "guide.md"))) })
		writeFile(t, guidePath, markerExample+"local line\n")
		commitAll(t, fixture.repository, "extend the guide")

		output, err := fixture.run(t, binary, "sync", "qqq")
		require.NoError(t, err, output)
		require.Equal(t, markerExample+"local line\n", readTextFile(t, guidePath))
		require.Equal(t, markerExample+"local line\n", runGit(t, fixture.remote, "show", "qqq:guide.md"))
	})
}
