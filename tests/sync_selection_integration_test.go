package tests

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSyncLocalRemoteLinksFromSubdirectory(t *testing.T) {
	t.Parallel()
	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	const name = "issue#100%Project.git"
	remote := filepath.Join(workspace, name)
	initializeBareGitRepository(t, remote)
	slashPath := "/" + strings.TrimPrefix(filepath.ToSlash(remote), "/")
	want := (&url.URL{Scheme: "file", Path: slashPath}).String()

	for _, test := range []struct{ name, target string }{
		{"relative", "../" + name},
		{"file_url", "file://" + slashPath},
	} {
		t.Run(test.name, func(t *testing.T) {
			project, err := os.MkdirTemp(workspace, "project")
			require.NoError(t, err)
			arguments := []string{"sync", test.target}
			output, err := runBinaryIntegrationCommand(t, binary, project, nil, syncMergedBranchIntegrationTimeout, arguments)
			require.NoError(t, err, output)
			require.Contains(t, output, "CLONED: "+want+"\n")

			// Git converts relative clone sources to absolute origins.
			runGit(t, project, "remote", "set-url", "origin", test.target)
			nested, err := os.MkdirTemp(project, "src")
			require.NoError(t, err)
			output, err = runBinaryIntegrationCommand(t, binary, nested, nil, syncMergedBranchIntegrationTimeout, arguments)
			require.NoError(t, err, output)
			require.Contains(t, output, "ATTACHED: "+want+"\n")
		})
	}
}

func TestSyncShowsOpenPullRequestOnRepeat(t *testing.T) {
	t.Parallel()
	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	fixture := newSyncFixture(t, "master")
	output, err := fixture.run(t, binary, "sync")
	require.NoError(t, err, output)
	require.Contains(t, output, "→ master (repository): "+syncFixtureRepositoryURL+"\n")
	require.Empty(t, readTextFile(t, fixture.githubLog))

	writeFile(t, filepath.Join(fixture.repository, "work.txt"), "initial change\n")
	output, err = fixture.run(t, binary, "sync")
	require.NoError(t, err, output)
	require.Contains(t, output, "(pull request created): "+syncFixturePullRequestURL+"\n")
	branch := strings.TrimSpace(runGit(t, fixture.repository, "branch", "--show-current"))

	for _, stage := range []string{"unchanged", "updated"} {
		t.Run(stage, func(t *testing.T) {
			if stage == "updated" {
				writeFile(t, filepath.Join(fixture.repository, "work.txt"), "another change\n")
			}
			output, err := fixture.run(t, binary, "sync")
			require.NoError(t, err, output)
			require.Contains(t, output, "→ "+branch+" (pull request): "+syncFixturePullRequestURL+"\n")
			require.NotContains(t, output, "pull request created")
			require.Equal(t, 1, strings.Count(output, syncFixturePullRequestURL))
			require.Equal(t, 1, strings.Count(readTextFile(t, fixture.githubLog), "created-pr "))
		})
	}
}

func TestSyncExplicitBranchNamesHaveEqualBehavior(t *testing.T) {
	t.Parallel()

	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	for _, branch := range []string{"main", "master", "qqq", "wwww", "default", "release/trunk"} {
		for _, role := range []string{"default", "new"} {
			t.Run(branch+"/"+role, func(t *testing.T) {
				t.Parallel()
				defaultBranch := "base"
				if role == "default" {
					defaultBranch = branch
				}
				fixture := newSyncFixture(t, defaultBranch)
				base := strings.TrimSpace(runGit(t, fixture.remote, "rev-parse", defaultBranch))
				writeFile(t, filepath.Join(fixture.repository, "work.txt"), "file work\n")
				output, err := fixture.run(t, binary, "sync", branch)
				require.NoError(t, err, output)
				require.Equal(t, branch, strings.TrimSpace(runGit(t, fixture.repository, "branch", "--show-current")))
				require.Equal(t, "file work\n", runGit(t, fixture.remote, "show", branch+":work.txt"))
				require.Equal(t, strings.TrimSpace(runGit(t, fixture.repository, "rev-parse", "HEAD")), strings.TrimSpace(runGit(t, fixture.remote, "rev-parse", branch)))
				require.Empty(t, runGit(t, fixture.repository, "status", "--porcelain"))
				log := readTextFile(t, fixture.githubLog)
				require.NotContains(t, log, "/branches/", "sync must not query branch protection")
				if role == "default" {
					require.Empty(t, log)
					require.Contains(t, output, "→ "+branch+" (repository): "+syncFixtureRepositoryURL+"\n")
					require.NotContains(t, output, "(pull request created)")
				} else {
					require.Contains(t, output, "→ "+branch+" (pull request created): "+syncFixturePullRequestURL+"\n")
					require.NotContains(t, output, "pull request skipped")
					require.Contains(t, log, "created-pr --base base --head "+branch+" ")
					require.Equal(t, base, strings.TrimSpace(runGit(t, fixture.remote, "rev-parse", defaultBranch)))
					require.Equal(t, "origin/"+branch, strings.TrimSpace(runGit(t, fixture.repository, "rev-parse", "--abbrev-ref", "@{upstream}")))
				}
			})
		}
	}
}

func TestSyncDefaultSelectionAndWorkStates(testInstance *testing.T) {
	testInstance.Parallel()

	binaryPath := buildIntegrationBinary(testInstance, integrationRepositoryRoot(testInstance))
	for _, scenario := range []struct {
		name     string
		branch   string
		dirty    bool
		ahead    bool
		behind   bool
		stash    bool
		implicit bool
	}{
		{name: "implicit_dirty", branch: "qqq", dirty: true, implicit: true},
		{name: "implicit_ahead", branch: "qqq", ahead: true, implicit: true},
		{name: "explicit_dirty", branch: "qqq", dirty: true},
		{name: "explicit_ahead", branch: "qqq", ahead: true},
		{name: "explicit_diverged", branch: "qqq", ahead: true, behind: true},
		{name: "explicit_dirty_diverged", branch: "qqq", dirty: true, ahead: true, behind: true},
		{name: "explicit_behind", branch: "qqq", behind: true},
		{name: "explicit_current", branch: "qqq"},
		{name: "explicit_stash", branch: "qqq", dirty: true, behind: true, stash: true},
	} {
		testInstance.Run(scenario.name, func(testInstance *testing.T) {
			fixture := newSyncFixture(testInstance, scenario.branch)
			if scenario.ahead {
				fixture.commitFile(testInstance, "local.txt", "local work\n")
			}
			localBefore := strings.TrimSpace(runGit(testInstance, fixture.repository, "rev-parse", "HEAD"))
			if scenario.behind {
				upstream := filepath.Join(fixture.workspace, "upstream")
				runGitWithDir(testInstance, "", "clone", fixture.remote, upstream)
				configureGitIdentity(testInstance, upstream)
				require.NoError(testInstance, os.WriteFile(filepath.Join(upstream, "remote.txt"), []byte("remote work\n"), 0o644))
				runGit(testInstance, upstream, "add", "remote.txt")
				runGit(testInstance, upstream, "commit", "-m", "remote work")
				runGit(testInstance, upstream, "push", "origin", scenario.branch)
			}
			remoteBefore := strings.TrimSpace(runGit(testInstance, fixture.remote, "rev-parse", "HEAD"))
			if scenario.dirty {
				require.NoError(testInstance, os.WriteFile(filepath.Join(fixture.repository, "README.md"), []byte("pending work\n"), 0o644))
				runGit(testInstance, fixture.repository, "add", "README.md")
			}

			arguments := []string{"sync"}
			if !scenario.implicit {
				arguments = append(arguments, scenario.branch)
			}
			if scenario.stash {
				arguments = append(arguments, "--stash")
			}
			output, runError := fixture.run(testInstance, binaryPath, arguments...)
			require.NoError(testInstance, runError, output)
			require.Contains(testInstance, output, "SYNCED:")
			require.NotContains(testInstance, output, "SYNC_SWITCH_ROLLBACK")
			currentBranch := strings.TrimSpace(runGit(testInstance, fixture.repository, "branch", "--show-current"))
			githubLog := readTextFile(testInstance, fixture.githubLog)
			gitLog := readTextFile(testInstance, fixture.gitLog)
			if scenario.implicit {
				require.NotEqual(testInstance, scenario.branch, currentBranch)
				require.Contains(testInstance, output, "→ "+currentBranch+" (pull request created): "+syncFixturePullRequestURL+"\n")
				require.Contains(testInstance, githubLog, "created-pr --base "+scenario.branch+" --head "+currentBranch)
				require.NotContains(testInstance, githubLog, "--draft")
				require.Equal(testInstance, localBefore, strings.TrimSpace(runGit(testInstance, fixture.repository, "rev-parse", scenario.branch)))
				require.Equal(testInstance, remoteBefore, strings.TrimSpace(runGit(testInstance, fixture.remote, "rev-parse", scenario.branch)))
				require.NotContains(testInstance, gitLog, "push origin "+scenario.branch+" ")
			} else {
				require.Equal(testInstance, scenario.branch, currentBranch)
				require.Empty(testInstance, githubLog)
			}
			require.Equal(testInstance, strings.TrimSpace(runGit(testInstance, fixture.remote, "rev-parse", currentBranch)), strings.TrimSpace(runGit(testInstance, fixture.repository, "rev-parse", "HEAD")))
			runGit(testInstance, fixture.repository, "merge-base", "--is-ancestor", localBefore, currentBranch)
			runGit(testInstance, fixture.repository, "merge-base", "--is-ancestor", remoteBefore, currentBranch)
			if !scenario.implicit && (scenario.dirty && !scenario.stash || scenario.ahead) {
				require.Contains(testInstance, gitLog, "push origin "+scenario.branch+" ")
			}
			if scenario.dirty {
				require.Equal(testInstance, "pending work\n", readTextFile(testInstance, filepath.Join(fixture.repository, "README.md")))
			}
			status := strings.TrimSpace(runGit(testInstance, fixture.repository, "status", "--porcelain"))
			if scenario.stash {
				require.Equal(testInstance, "M  README.md", status)
			} else {
				require.Empty(testInstance, status)
			}
		})
	}
}

func TestSyncExplicitBranchWithoutReviewDelta(t *testing.T) {
	t.Parallel()

	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	for _, state := range []string{"new", "local", "remote", "local_remote", "new_stashed", "local_equivalent", "remote_equivalent"} {
		t.Run(state, func(t *testing.T) {
			fixture := newSyncFixture(t, "qqq")
			initial := strings.TrimSpace(runGit(t, fixture.repository, "rev-parse", "HEAD"))
			if state == "local" || state == "local_remote" {
				runGit(t, fixture.repository, "branch", "wwww")
			}
			if state == "remote" || state == "local_remote" {
				runGit(t, fixture.repository, "push", "origin", "qqq:refs/heads/wwww")
			}
			if state == "local_equivalent" || state == "remote_equivalent" {
				runGit(t, fixture.repository, "switch", "-c", "wwww")
				fixture.commitFile(t, "README.md", "temporary work\n")
				fixture.commitFile(t, "README.md", "initial\n")
				if state == "remote_equivalent" {
					runGit(t, fixture.repository, "push", "-u", "origin", "wwww")
				}
			}
			selectedTip := strings.TrimSpace(runGit(t, fixture.repository, "rev-parse", "HEAD"))
			args := []string{"sync", "wwww"}
			if state == "new_stashed" {
				writeFile(t, filepath.Join(fixture.repository, "README.md"), "stashed work\n")
				args = append(args, "--stash")
			}
			output, err := fixture.run(t, binary, args...)
			require.NoError(t, err, output)
			require.Contains(t, output, "SYNCED:")
			require.NotContains(t, output, "(created)")
			require.NotContains(t, output, "(pull request created)")
			require.Contains(t, output, `pull request skipped for "wwww": no file changes against review base "qqq"`)
			require.Contains(t, output, "→ wwww (repository): "+syncFixtureRepositoryURL+"\n")
			require.Equal(t, "wwww", strings.TrimSpace(runGit(t, fixture.repository, "branch", "--show-current")))
			require.Equal(t, selectedTip, strings.TrimSpace(runGit(t, fixture.remote, "rev-parse", "wwww")))
			require.Equal(t, initial, strings.TrimSpace(runGit(t, fixture.repository, "rev-parse", "qqq")))
			require.NotContains(t, readTextFile(t, fixture.githubLog), "pr create ")
			if state == "new_stashed" {
				require.Equal(t, "stashed work\n", readTextFile(t, filepath.Join(fixture.repository, "README.md")))
			} else {
				require.Empty(t, runGit(t, fixture.repository, "status", "--porcelain"))
			}
			require.Empty(t, runGit(t, fixture.repository, "stash", "list"))
			if state != "new_stashed" {
				output, err = fixture.run(t, binary, "sync")
				require.NoError(t, err, output)
				require.NotContains(t, output, "(created)")
				require.NotContains(t, output, "(pull request created)")
				require.Contains(t, output, `pull request skipped for "wwww": no file changes against review base "qqq"`)
				require.NotContains(t, readTextFile(t, fixture.githubLog), "pr create ")
			}
		})
	}
}

func TestSyncEmptyReviewPushRejection(t *testing.T) {
	t.Parallel()
	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	fixture := newSyncFixture(t, "qqq")
	runGit(t, fixture.remote, "config", "receive.hideRefs", "refs/heads/empty-review")
	output, err := fixture.run(t, binary, "sync", "empty-review")
	require.Error(t, err, output)
	require.Contains(t, output, "SYNC_PUSH_REJECTED")
	require.NotContains(t, output, "pull request skipped")
	require.NotContains(t, output, "(pull request created)")
	require.NotContains(t, output, "SYNCED:")
	require.NotContains(t, output, "SYNC_SWITCH_ROLLBACK")
	require.Equal(t, "empty-review", strings.TrimSpace(runGit(t, fixture.repository, "branch", "--show-current")))
	require.NotContains(t, readTextFile(t, fixture.githubLog), "pr create ")
}

func TestSyncDirtyWorkAlreadyInReviewBase(t *testing.T) {
	t.Parallel()
	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	fixture := newSyncFixture(t, "qqq")
	runGit(t, fixture.repository, "switch", "-c", "existing-review")
	fixture.commitFile(t, "README.md", "already published work\n")
	runGit(t, fixture.repository, "push", "origin", "HEAD:qqq")
	runGit(t, fixture.repository, "switch", "qqq")
	runGit(t, fixture.repository, "switch", "-c", "duplicate-review")
	writeFile(t, filepath.Join(fixture.repository, "README.md"), "already published work\n")
	output, err := fixture.run(t, binary, "sync")
	require.NoError(t, err, output)
	require.Contains(t, output, `pull request skipped for "duplicate-review": no file changes against review base "qqq"`)
	require.NotContains(t, output, "(pull request created)")
	require.NotContains(t, output, "(created)")
	require.Empty(t, runGit(t, fixture.remote, "diff", "--name-only", "qqq", "duplicate-review"))
	require.Equal(t, "already published work\n", runGit(t, fixture.remote, "show", "duplicate-review:README.md"))
	require.Empty(t, runGit(t, fixture.repository, "status", "--porcelain"))
	require.Equal(t, "duplicate-review", strings.TrimSpace(runGit(t, fixture.repository, "branch", "--show-current")))
	require.NotContains(t, readTextFile(t, fixture.githubLog), "pr create ")
}

func TestSyncWithoutDestinationCreatesBranchOnlyForWork(testInstance *testing.T) {
	testInstance.Parallel()

	binaryPath := buildIntegrationBinary(testInstance, integrationRepositoryRoot(testInstance))
	for _, dirty := range []bool{false, true} {
		testInstance.Run(fmt.Sprintf("dirty_%t", dirty), func(testInstance *testing.T) {
			fixture := newSyncFixture(testInstance, "qqq")
			originalHead := strings.TrimSpace(runGit(testInstance, fixture.repository, "rev-parse", "HEAD"))

			if dirty {
				writeFile(testInstance, filepath.Join(fixture.repository, "README.md"), "pending work\n")
			}
			output, runError := fixture.run(testInstance, binaryPath, "sync")
			require.NoError(testInstance, runError, output)
			current := strings.TrimSpace(runGit(testInstance, fixture.repository, "branch", "--show-current"))
			if dirty {
				require.NotEqual(testInstance, "qqq", current)
			} else {
				require.Equal(testInstance, "qqq", current)
				require.Equal(testInstance, "qqq", strings.TrimSpace(runGit(testInstance, fixture.remote, "for-each-ref", "--format=%(refname:short)", "refs/heads/")))
			}
			require.NotEmpty(testInstance, current)
			require.Equal(testInstance, originalHead, strings.TrimSpace(runGit(testInstance, fixture.repository, "rev-parse", "qqq")))
			require.Equal(testInstance, originalHead, strings.TrimSpace(runGit(testInstance, fixture.remote, "rev-parse", "qqq")))
			require.Equal(testInstance, strings.TrimSpace(runGit(testInstance, fixture.repository, "rev-parse", "HEAD")), strings.TrimSpace(runGit(testInstance, fixture.remote, "rev-parse", current)))
			require.NotContains(testInstance, readTextFile(testInstance, fixture.githubLog), "api repos/owner/project/branches/")
			if dirty {
				require.Equal(testInstance, "pending work\n", runGit(testInstance, fixture.remote, "show", current+":README.md"))
			} else {
				require.Equal(testInstance, originalHead, strings.TrimSpace(runGit(testInstance, fixture.repository, "rev-parse", "HEAD")))
				require.NotContains(testInstance, readTextFile(testInstance, fixture.githubLog), "pr create ")
			}
			require.Empty(testInstance, runGit(testInstance, fixture.repository, "status", "--porcelain"))
		})
	}
}

func TestSyncDefaultCreatesFreshBranchWithNarrowFetch(t *testing.T) {
	t.Parallel()

	binary := buildIntegrationBinary(t, integrationRepositoryRoot(t))
	fixture := newSyncFixture(t, "qqq")
	fixture.commitFile(t, "local.txt", "unpublished work\n")
	output, err := fixture.run(t, binary, "sync")
	require.NoError(t, err, output)
	first := strings.TrimSpace(runGit(t, fixture.repository, "branch", "--show-current"))
	head := strings.TrimSpace(runGit(t, fixture.repository, "rev-parse", "HEAD"))
	runGit(t, fixture.repository, "switch", "qqq")
	runGit(t, fixture.repository, "branch", "-D", first)
	runGit(t, fixture.repository, "update-ref", "-d", "refs/remotes/origin/"+first)
	runGit(t, fixture.repository, "config", "remote.origin.fetch", "+refs/heads/qqq:refs/remotes/origin/qqq")
	output, err = fixture.run(t, binary, "sync")
	require.NoError(t, err, output)
	second := strings.TrimSpace(runGit(t, fixture.repository, "branch", "--show-current"))
	require.NotEqual(t, first, second)
	require.NotEqual(t, "qqq", second)
	require.Equal(t, head, strings.TrimSpace(runGit(t, fixture.remote, "rev-parse", first)))
	require.Equal(t, head, strings.TrimSpace(runGit(t, fixture.remote, "rev-parse", second)))
	require.Equal(t, 2, strings.Count(readTextFile(t, fixture.githubLog), "created-pr --base qqq --head "))
}

func TestSyncDefaultCreatesNewBranchOnEachInvocation(testInstance *testing.T) {
	testInstance.Parallel()

	binaryPath := buildIntegrationBinary(testInstance, integrationRepositoryRoot(testInstance))
	fixture := newSyncFixture(testInstance, "qqq")
	fixture.commitFile(testInstance, "local.txt", "local work\n")

	output, runError := fixture.run(testInstance, binaryPath, "sync")
	require.NoError(testInstance, runError, output)
	reviewBranch := strings.TrimSpace(runGit(testInstance, fixture.repository, "branch", "--show-current"))
	runGit(testInstance, fixture.repository, "switch", "qqq")
	output, runError = fixture.run(testInstance, binaryPath, "sync")
	require.NoError(testInstance, runError, output)
	require.NotEqual(testInstance, reviewBranch, strings.TrimSpace(runGit(testInstance, fixture.repository, "branch", "--show-current")))
	require.Equal(testInstance, 2, strings.Count(readTextFile(testInstance, fixture.githubLog), "created-pr --base qqq --head "))
}

func TestSyncGeneratedBranchUsesConfiguredReviewMetadata(testInstance *testing.T) {
	testInstance.Parallel()

	binaryPath := buildIntegrationBinary(testInstance, integrationRepositoryRoot(testInstance))
	fixture := newSyncFixture(testInstance, "qqq")
	fixture.commitFile(testInstance, "local.txt", "local work\n")

	configuration := strings.Replace(readTextFile(testInstance, fixture.config), "remote: origin", "remote: origin\n      pull_request:\n        title: Explicit review title\n        body: Explicit review body", 1)
	require.NoError(testInstance, os.WriteFile(fixture.config, []byte(configuration), 0o600))
	output, runError := fixture.run(testInstance, binaryPath, "sync")
	require.NoError(testInstance, runError, output)
	require.Contains(testInstance, readTextFile(testInstance, fixture.githubLog), "--title Explicit review title --body Explicit review body")
	require.Zero(testInstance, fixture.llmCalls.Load())
}

func TestSyncGeneratedBranchKeepsExistingReviewBase(testInstance *testing.T) {
	testInstance.Parallel()

	binaryPath := buildIntegrationBinary(testInstance, integrationRepositoryRoot(testInstance))
	fixture := newSyncFixture(testInstance, "qqq")
	fixture.commitFile(testInstance, "local.txt", "local work\n")

	output, runError := fixture.run(testInstance, binaryPath, "sync")
	require.NoError(testInstance, runError, output)
	reviewBranch := strings.TrimSpace(runGit(testInstance, fixture.repository, "branch", "--show-current"))
	runGit(testInstance, fixture.repository, "push", "origin", "qqq:refs/heads/other-base")
	log := strings.Replace(readTextFile(testInstance, fixture.githubLog), "created-pr --base qqq --head "+reviewBranch, "created-pr --base other-base --head "+reviewBranch, 1)
	require.NoError(testInstance, os.WriteFile(fixture.githubLog, []byte(log), 0o600))
	runGit(testInstance, fixture.repository, "switch", "qqq")
	output, runError = fixture.run(testInstance, binaryPath, "sync")
	require.NoError(testInstance, runError, output)
	currentBranch := strings.TrimSpace(runGit(testInstance, fixture.repository, "branch", "--show-current"))
	require.NotEqual(testInstance, reviewBranch, currentBranch)
	require.Contains(testInstance, readTextFile(testInstance, fixture.githubLog), "created-pr --base qqq --head "+currentBranch)
}

func TestSyncExplicitDefaultFromFeaturePreservesTargetScope(testInstance *testing.T) {
	testInstance.Parallel()

	binaryPath := buildIntegrationBinary(testInstance, integrationRepositoryRoot(testInstance))
	fixture := newSyncFixture(testInstance, "qqq")
	runGit(testInstance, fixture.repository, "switch", "-c", "feature/source")
	fixture.commitFile(testInstance, "feature.txt", "unrelated feature\n")
	sourceHead := strings.TrimSpace(runGit(testInstance, fixture.repository, "rev-parse", "HEAD"))
	require.NoError(testInstance, os.WriteFile(filepath.Join(fixture.repository, "README.md"), []byte("pending work\n"), 0o644))

	output, runError := fixture.run(testInstance, binaryPath, "sync", "qqq")
	require.NoError(testInstance, runError, output)
	require.Equal(testInstance, sourceHead, strings.TrimSpace(runGit(testInstance, fixture.repository, "rev-parse", "feature/source")))
	require.NoFileExists(testInstance, filepath.Join(fixture.repository, "feature.txt"))
	require.Equal(testInstance, "pending work\n", readTextFile(testInstance, filepath.Join(fixture.repository, "README.md")))
	require.Equal(testInstance, "qqq", strings.TrimSpace(runGit(testInstance, fixture.repository, "branch", "--show-current")))
	require.NotContains(testInstance, readTextFile(testInstance, fixture.githubLog), "pr create ")
}
