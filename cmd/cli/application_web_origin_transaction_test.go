package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/web"
)

type reviewedOriginReadHook struct {
	webGitRepositoryManager
	afterRead func()
}

func (manager *reviewedOriginReadHook) GetRemoteURL(ctx context.Context, path, remote string) (string, error) {
	url, err := manager.webGitRepositoryManager.GetRemoteURL(ctx, path, remote)
	if callback := manager.afterRead; callback != nil && err == nil {
		manager.afterRead = nil
		callback()
	}
	return url, err
}

func TestWebReviewedOriginRejectsAReorderAfterReadingThePrimaryURL(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	path := newOriginPlanCheckout(t, canonicalPath(t, t.TempDir()), "repo")
	const original = originPlanFixtureSSH + "repo.git"
	const secondary = "git@github.com:mirror/repo.git"
	runGitCommand(t, path, "config", "--local", "--add", originFetchURLSetting, secondary)

	git, repositories, err := NewApplication().webGitDependencies()
	require.NoError(t, err)
	checkout, err := readReviewedCheckout(t.Context(), git, path)
	require.NoError(t, err)
	hook := &reviewedOriginReadHook{
		webGitRepositoryManager: repositories,
		afterRead: func() {
			runGitCommand(t, path, "config", "--local", "--unset-all", originFetchURLSetting)
			runGitCommand(t, path, "config", "--local", "--add", originFetchURLSetting, secondary)
			runGitCommand(t, path, "config", "--local", "--add", originFetchURLSetting, original)
		},
	}
	target, _ := prepareWebOriginTarget(t.Context(), git, hook, checkout, web.OperationPlanRequest{
		SourceProtocol: "ssh", TargetProtocol: "https",
	}, web.OperationPlanTarget{Path: path})
	require.Equal(t, web.OperationPlanReady, target.Status, target.Message)

	require.ErrorIs(t, target.Apply(t.Context()), errWebOriginChanged)
	require.Equal(t, secondary+"\n"+original+"\n", runGitCommandOutput(t, path, "remote", "get-url", "--all", "origin"))
	require.NoFileExists(t, filepath.Join(checkout.commonDir, "config.lock"))
}

func TestWebReviewedOriginRejectsNewLinkedCheckoutDisclosure(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	path := newOriginPlanCheckout(t, root, "repo")
	plan := NewApplication().newWebOperationPlanner([]string{root})
	request := web.OperationPlanRequest{
		Kind: web.AuditChangeKindConvertProtocol, TargetKind: web.OperationTargetCheckouts, Paths: []string{path},
		SourceProtocol: "ssh", TargetProtocol: "https",
	}
	targets, err := plan(t.Context(), request)
	require.NoError(t, err)
	require.Len(t, targets, 1)
	require.Equal(t, web.OperationPlanReady, targets[0].Status, targets[0].Message)
	require.Empty(t, targets[0].Message)

	// A metadata entry models newly registered sharing without creating a separate checkout.
	require.NoError(t, os.MkdirAll(filepath.Join(path, ".git", "worktrees", "newly-registered"), 0o755))
	require.ErrorContains(t, targets[0].Apply(t.Context()), "linked checkout")
	require.Equal(t, originPlanFixtureSSH+"repo.git\n", runGitCommandOutput(t, path, "remote", "get-url", "origin"))
	current, err := plan(t.Context(), request)
	require.NoError(t, err)
	require.Len(t, current, 1)
	require.Equal(t, web.OperationPlanReady, current[0].Status, current[0].Message)
	require.Contains(t, current[0].Message, "linked checkout")
}

type reviewedConfigEditHook struct {
	execshellGitExecutor
	beforeEdit func(context.Context)
}

func (executor reviewedConfigEditHook) ExecuteGit(ctx context.Context, command execshell.CommandDetails) (execshell.ExecutionResult, error) {
	if slices.Contains(command.Arguments, "--replace-all") {
		executor.beforeEdit(ctx)
	}
	return executor.execshellGitExecutor.ExecuteGit(ctx, command)
}

func TestWebReviewedOriginExcludesOtherGitWritersAndPreservesRecentSettings(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("LC_ALL", "C")
	path := newOriginPlanCheckout(t, canonicalPath(t, t.TempDir()), "repo")
	git, repositories, err := NewApplication().webGitDependencies()
	require.NoError(t, err)
	checkout, err := readReviewedCheckout(t.Context(), git, path)
	require.NoError(t, err)
	var competingWriterRan bool
	hook := reviewedConfigEditHook{
		execshellGitExecutor: git,
		beforeEdit: func(ctx context.Context) {
			competingWriterRan = true
			writer := exec.CommandContext(ctx, "git", "-C", path, "config", "--local", "gix.reviewed-test", "competing")
			output, err := writer.CombinedOutput()
			require.Error(t, err)
			require.Contains(t, string(output), "could not lock config file")
		},
	}
	target, _ := prepareWebOriginTarget(t.Context(), hook, repositories, checkout, web.OperationPlanRequest{
		SourceProtocol: "ssh", TargetProtocol: "https",
	}, web.OperationPlanTarget{Path: path})
	require.Equal(t, web.OperationPlanReady, target.Status, target.Message)
	runGitCommand(t, path, "config", "--local", "gix.reviewed-test", "latest")

	require.NoError(t, target.Apply(t.Context()))
	require.True(t, competingWriterRan)
	require.Equal(t, "latest\n", runGitCommandOutput(t, path, "config", "--local", "--get", "gix.reviewed-test"))
	require.Equal(t, target.Proposed+"\n", runGitCommandOutput(t, path, "remote", "get-url", "origin"))
	require.NoFileExists(t, filepath.Join(checkout.commonDir, "config.lock"))
}

func TestWebReviewedOriginDoesNotRemoveAnotherGitWritersLock(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	path := newOriginPlanCheckout(t, root, "repo")
	targets, err := NewApplication().newWebOperationPlanner([]string{root})(t.Context(), web.OperationPlanRequest{
		Kind: web.AuditChangeKindConvertProtocol, TargetKind: web.OperationTargetCheckouts, Paths: []string{path},
		SourceProtocol: "ssh", TargetProtocol: "https",
	})
	require.NoError(t, err)
	require.Len(t, targets, 1)
	require.Equal(t, web.OperationPlanReady, targets[0].Status, targets[0].Message)

	config := filepath.Join(path, ".git", "config")
	require.NoError(t, os.Link(config, config+".lock"))
	require.ErrorContains(t, targets[0].Apply(t.Context()), "lock Git config")
	require.FileExists(t, config+".lock")
	require.Equal(t, originPlanFixtureSSH+"repo.git\n", runGitCommandOutput(t, path, "remote", "get-url", "origin"))
}

func TestWebReviewedOriginPreservesTheLocalConfigSymlink(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	path := newOriginPlanCheckout(t, root, "repo")
	link := filepath.Join(path, ".git", "config")
	config := filepath.Join(t.TempDir(), "repository-config")
	require.NoError(t, os.Rename(link, config))
	require.NoError(t, os.Symlink(config, link))
	plan := NewApplication().newWebOperationPlanner([]string{root})
	targets, err := plan(t.Context(), web.OperationPlanRequest{
		Kind: web.AuditChangeKindConvertProtocol, TargetKind: web.OperationTargetCheckouts, Paths: []string{path},
		SourceProtocol: "ssh", TargetProtocol: "https",
	})
	require.NoError(t, err)
	require.Len(t, targets, 1)
	require.Equal(t, web.OperationPlanReady, targets[0].Status, targets[0].Message)

	require.NoError(t, targets[0].Apply(t.Context()))
	destination, err := os.Readlink(link)
	require.NoError(t, err)
	require.Equal(t, config, destination)
	require.Equal(t, targets[0].Proposed+"\n", runGitCommandOutput(t, path, "config", "--file", config, "--get", originFetchURLSetting))
}

func TestWebOriginPlanGroupsCheckoutsSharingAConfigFile(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := t.TempDir()
	first := newOriginPlanCheckout(t, root, "first")
	second := newOriginPlanCheckout(t, root, "second")
	secondConfig := filepath.Join(second, ".git", "config")
	require.NoError(t, os.Remove(secondConfig))
	require.NoError(t, os.Symlink(filepath.Join(first, ".git", "config"), secondConfig))

	targets, err := NewApplication().newWebOperationPlanner([]string{root})(t.Context(), web.OperationPlanRequest{
		Kind: web.AuditChangeKindConvertProtocol, TargetKind: web.OperationTargetCheckouts, Paths: []string{first, second},
		SourceProtocol: "ssh", TargetProtocol: "https",
	})
	require.NoError(t, err)
	require.Len(t, targets, 2)
	require.Equal(t, first, targets[0].Path)
	require.Equal(t, web.OperationPlanReady, targets[0].Status, targets[0].Message)
	require.Equal(t, second, targets[1].Path)
	require.Equal(t, web.OperationPlanSkipped, targets[1].Status, targets[1].Message)
	require.Contains(t, targets[1].Message, first)
	require.Nil(t, targets[1].Apply)

	require.NoError(t, targets[0].Apply(t.Context()))
	require.Equal(t, targets[0].Proposed+"\n", runGitCommandOutput(t, second, "remote", "get-url", "origin"))
}
