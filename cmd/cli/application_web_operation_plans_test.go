package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tyemirov/gix/internal/web"
)

const originPlanFixtureSSH = "git@github.com:example/"

func newOriginPlanCheckout(t *testing.T, parent, name string) string {
	t.Helper()
	path := createTestRepository(t, filepath.Join(parent, name))
	runGitCommand(t, path, "remote", "add", "origin", originPlanFixtureSSH+name+".git")
	return path
}

func TestWebOperationPlannerUsesExactCheckoutsAndFreezesFolderDiscovery(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	folder := canonicalPath(t, t.TempDir())
	parent := newOriginPlanCheckout(t, folder, "parent")
	child := newOriginPlanCheckout(t, parent, "child")
	alias := filepath.Join(folder, "alias")
	require.NoError(t, os.Symlink(parent, alias))
	plan := NewApplication().newWebOperationPlanner([]string{folder})

	prepare := func(kind web.OperationTargetKind, paths ...string) []web.OperationPlanTarget {
		t.Helper()
		targets, err := plan(t.Context(), web.OperationPlanRequest{
			Kind: web.AuditChangeKindConvertProtocol, TargetKind: kind, Paths: paths,
			SourceProtocol: "ssh", TargetProtocol: "https",
		})
		require.NoError(t, err)
		return targets
	}
	origin := func(path string) string {
		return strings.TrimSuffix(runGitCommandOutput(t, path, "remote", "get-url", "origin"), "\n")
	}
	resetOrigin := func(path string) {
		t.Helper()
		runGitCommand(t, path, "remote", "set-url", "origin", originPlanFixtureSSH+filepath.Base(path)+".git")
	}

	onlyParent := prepare(web.OperationTargetCheckouts, parent, alias)
	require.Len(t, onlyParent, 1)
	require.Equal(t, parent, onlyParent[0].Path)
	require.Equal(t, web.OperationPlanReady, onlyParent[0].Status, onlyParent[0].Message)
	require.Equal(t, originPlanFixtureSSH+"parent.git", origin(parent))
	require.Equal(t, "https://github.com/example/parent.git", onlyParent[0].Proposed)
	require.NoError(t, onlyParent[0].Apply(t.Context()))
	require.Equal(t, onlyParent[0].Proposed, origin(parent))
	require.Equal(t, originPlanFixtureSSH+"child.git", origin(child))

	resetOrigin(parent)
	both := prepare(web.OperationTargetCheckouts, parent, child)
	require.Len(t, both, 2)
	for index, path := range []string{parent, child} {
		require.Equal(t, path, both[index].Path)
		require.Equal(t, web.OperationPlanReady, both[index].Status, both[index].Message)
		require.NoError(t, both[index].Apply(t.Context()))
		require.Equal(t, both[index].Proposed, origin(path))
	}

	resetOrigin(parent)
	resetOrigin(child)
	recursive := prepare(web.OperationTargetFolders, folder)
	require.Len(t, recursive, 2)
	newChild := newOriginPlanCheckout(t, parent, "after-preview")
	for _, target := range recursive {
		require.Equal(t, web.OperationPlanReady, target.Status, target.Message)
		require.NoError(t, target.Apply(t.Context()))
	}
	require.Equal(t, "https://github.com/example/parent.git", origin(parent))
	require.Equal(t, "https://github.com/example/child.git", origin(child))
	require.Equal(t, originPlanFixtureSSH+"after-preview.git", origin(newChild))

	outside := newOriginPlanCheckout(t, t.TempDir(), "outside")
	_, err := plan(t.Context(), web.OperationPlanRequest{
		Kind: web.AuditChangeKindConvertProtocol, TargetKind: web.OperationTargetCheckouts, Paths: []string{outside},
		SourceProtocol: "ssh", TargetProtocol: "https",
	})
	require.ErrorIs(t, err, web.ErrTargetOutsideScope)
}

func TestWebOperationPlannerProtectsReviewedOriginAndOtherURLs(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	folder := t.TempDir()
	repository := newOriginPlanCheckout(t, folder, "repo")
	const secondary = "git@github.com:mirror/repo.git"
	const push = "git@github.com:push/repo.git"
	runGitCommand(t, repository, "remote", "set-url", "--add", "origin", secondary)
	runGitCommand(t, repository, "remote", "set-url", "--push", "origin", push)
	setPrimary := func(url string) {
		current := strings.TrimSuffix(runGitCommandOutput(t, repository, "remote", "get-url", "origin"), "\n")
		runGitCommand(t, repository, "remote", "set-url", "origin", url, "^"+regexp.QuoteMeta(current)+"$")
	}

	prepare := func() web.OperationPlanTarget {
		t.Helper()
		targets, err := NewApplication().newWebOperationPlanner([]string{folder})(t.Context(), web.OperationPlanRequest{
			Kind: web.AuditChangeKindConvertProtocol, TargetKind: web.OperationTargetCheckouts, Paths: []string{repository},
			SourceProtocol: "ssh", TargetProtocol: "https",
		})
		require.NoError(t, err)
		require.Len(t, targets, 1)
		return targets[0]
	}

	stale := prepare()
	require.Equal(t, web.OperationPlanReady, stale.Status, stale.Message)
	setPrimary(originPlanFixtureSSH + "changed.git")
	require.ErrorIs(t, stale.Apply(t.Context()), errWebOriginChanged)
	require.Equal(t, originPlanFixtureSSH+"changed.git\n", runGitCommandOutput(t, repository, "remote", "get-url", "origin"))

	fresh := prepare()
	require.Equal(t, web.OperationPlanReady, fresh.Status, fresh.Message)
	require.NoError(t, fresh.Apply(t.Context()))
	require.Equal(t, fresh.Proposed+"\n"+secondary+"\n", runGitCommandOutput(t, repository, "remote", "get-url", "--all", "origin"))
	require.Equal(t, push+"\n", runGitCommandOutput(t, repository, "remote", "get-url", "--push", "origin"))

	setPrimary("https://private-fixture@github.com/example/repo.git")
	unsupported := prepare()
	require.Equal(t, web.OperationPlanBlocked, unsupported.Status)
	require.NotContains(t, unsupported.Current+unsupported.Message, "private-fixture")
	require.Nil(t, unsupported.Apply)

	setPrimary(originPlanFixtureSSH + "repo.git")
	runGitCommand(t, repository, "config", "url."+originPlanFixtureSSH+".insteadOf", "https://github.com/example/")
	rewritten := prepare()
	require.Equal(t, web.OperationPlanBlocked, rewritten.Status)
	require.Contains(t, rewritten.Message, "rewrite")
}

func TestWebCheckoutInspectorReportsLiteralWorkingTreeChanges(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	path := newOriginPlanCheckout(t, root, "repo")
	const literalFile = " untracked file "
	require.NoError(t, os.WriteFile(filepath.Join(path, literalFile), []byte("local"), 0o644))
	inspect := NewApplication().newWebCheckoutInspector([]string{root})

	details, err := inspect(t.Context(), path)
	require.NoError(t, err)
	require.Equal(t, path, details.Path)
	require.Equal(t, "master", details.CurrentBranch)
	require.NotEmpty(t, details.Head)
	require.Equal(t, originPlanFixtureSSH+"repo.git", details.Origin)
	require.Equal(t, []web.AuditDirtyFileEntry{{Status: "??", File: literalFile}}, details.Changes)
}

func TestWebCheckoutInspectorReadsUnbornBranch(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	path := t.TempDir()
	runGitCommand(t, path, "init", "--initial-branch=first")
	details, err := NewApplication().newWebCheckoutInspector([]string{path})(t.Context(), path)
	require.NoError(t, err)
	require.Equal(t, "first", details.CurrentBranch)
	require.Empty(t, details.Head)
	require.Empty(t, details.Origin)
	require.NotNil(t, details.Changes)
	require.Empty(t, details.Changes)
}

func TestWebOperationPlannerRejectsReplacementCheckoutWithSameOrigin(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	path := newOriginPlanCheckout(t, root, "repo")
	plan := NewApplication().newWebOperationPlanner([]string{root})
	targets, err := plan(t.Context(), web.OperationPlanRequest{
		Kind: web.AuditChangeKindConvertProtocol, TargetKind: web.OperationTargetCheckouts, Paths: []string{path},
		SourceProtocol: "ssh", TargetProtocol: "https",
	})
	require.NoError(t, err)
	require.Len(t, targets, 1)
	require.Equal(t, web.OperationPlanReady, targets[0].Status, targets[0].Message)

	require.NoError(t, os.Rename(path, filepath.Join(root, "original")))
	newOriginPlanCheckout(t, root, "repo")
	require.ErrorContains(t, targets[0].Apply(t.Context()), "checkout identity changed")
	require.Equal(t, originPlanFixtureSSH+"repo.git\n", runGitCommandOutput(t, path, "remote", "get-url", "origin"))
}

func TestWebOperationPlannerRejectsGitDirectoryOverrideForAnotherCheckout(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	parent := newOriginPlanCheckout(t, root, "parent")
	child := newOriginPlanCheckout(t, parent, "child")
	t.Chdir(parent)
	t.Setenv("GIT_DIR", filepath.Join(parent, ".git"))
	plan := NewApplication().newWebOperationPlanner([]string{root})

	targets, err := plan(t.Context(), web.OperationPlanRequest{
		Kind: web.AuditChangeKindConvertProtocol, TargetKind: web.OperationTargetCheckouts, Paths: []string{parent, child},
		SourceProtocol: "ssh", TargetProtocol: "https",
	})
	require.NoError(t, err)
	require.Len(t, targets, 2)
	require.Equal(t, web.OperationPlanReady, targets[0].Status, targets[0].Message)
	require.Equal(t, web.OperationPlanBlocked, targets[1].Status, targets[1].Message)
	require.Contains(t, targets[1].Message, "Git environment")
	require.Nil(t, targets[1].Apply)
}

func TestWebOperationPlannerUsesIgnoreRulesOutsideTheSelectedFolder(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := canonicalPath(t, t.TempDir())
	parent := newOriginPlanCheckout(t, root, "parent")
	folder := filepath.Join(parent, "vendor")
	ignored := newOriginPlanCheckout(t, folder, "ignored")
	included := newOriginPlanCheckout(t, folder, "included")
	require.NoError(t, os.WriteFile(
		filepath.Join(parent, ".gitignore"), []byte("/vendor/ignored/\n"), 0o644,
	))
	plan := NewApplication().newWebOperationPlanner([]string{folder})
	request := web.OperationPlanRequest{
		Kind: web.AuditChangeKindConvertProtocol, TargetKind: web.OperationTargetFolders, Paths: []string{folder},
		SourceProtocol: "ssh", TargetProtocol: "https",
	}
	targets, err := plan(t.Context(), request)
	require.NoError(t, err)
	require.Len(t, targets, 1)
	require.Equal(t, included, targets[0].Path)

	request.TargetKind, request.Paths = web.OperationTargetCheckouts, []string{ignored}
	targets, err = plan(t.Context(), request)
	require.NoError(t, err)
	require.Len(t, targets, 1)
	require.Equal(t, ignored, targets[0].Path)
}

func TestWebOperationPlannerUsesMultipleEnclosingCheckoutsAsIgnoreContext(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	outer := newOriginPlanCheckout(t, t.TempDir(), "outer")
	inner := newOriginPlanCheckout(t, outer, "ignored-inner")
	folder := filepath.Join(inner, "dependencies")
	newOriginPlanCheckout(t, folder, "nested")
	require.NoError(t, os.WriteFile(
		filepath.Join(outer, ".gitignore"), []byte("/ignored-inner/\n"), 0o644,
	))

	targets, err := NewApplication().newWebOperationPlanner([]string{folder})(t.Context(), web.OperationPlanRequest{
		Kind: web.AuditChangeKindConvertProtocol, TargetKind: web.OperationTargetFolders, Paths: []string{folder},
		SourceProtocol: "ssh", TargetProtocol: "https",
	})
	require.NoError(t, err)
	require.Empty(t, targets)
}

func TestWebOperationPlannerPreviewsDotGitHubRepository(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	path := newOriginPlanCheckout(t, root, ".github")
	application := NewApplication()
	details, err := application.newWebCheckoutInspector([]string{root})(t.Context(), path)
	require.NoError(t, err)
	require.Equal(t, originPlanFixtureSSH+".github.git", details.Origin)

	targets, err := application.newWebOperationPlanner([]string{root})(t.Context(), web.OperationPlanRequest{
		Kind: web.AuditChangeKindConvertProtocol, TargetKind: web.OperationTargetCheckouts, Paths: []string{path},
		SourceProtocol: "ssh", TargetProtocol: "https",
	})
	require.NoError(t, err)
	require.Len(t, targets, 1)
	require.Equal(t, web.OperationPlanReady, targets[0].Status, targets[0].Message)
	require.Equal(t, "https://github.com/example/.github.git", targets[0].Proposed)
	require.NoError(t, targets[0].Apply(t.Context()))
	require.Equal(t, targets[0].Proposed+"\n", runGitCommandOutput(t, path, "remote", "get-url", "origin"))
}
