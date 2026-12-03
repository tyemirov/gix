package syncflow

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/repos/shared"
	"github.com/tyemirov/utils/llm"
)

type localCommitTestClient func(context.Context, llm.ChatRequest) (string, error)

func (client localCommitTestClient) Chat(ctx context.Context, request llm.ChatRequest) (string, error) {
	return client(ctx, request)
}

type localCommitFixture struct {
	test       *testing.T
	repository string
	executor   *execshell.ShellExecutor
}

func newLocalCommitFixture(t *testing.T) localCommitFixture {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	executor, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
	require.NoError(t, err)
	fixture := localCommitFixture{test: t, repository: t.TempDir(), executor: executor}
	fixture.git("init", "--initial-branch=main")
	fixture.git("config", "user.name", "Gix Test")
	fixture.git("config", "user.email", "gix-test@example.invalid")
	return fixture
}

func (fixture localCommitFixture) git(arguments ...string) string {
	fixture.test.Helper()
	result, err := fixture.executor.ExecuteGit(context.Background(), execshell.CommandDetails{
		WorkingDirectory: fixture.repository, Arguments: arguments,
	})
	require.NoError(fixture.test, err)
	return result.StandardOutput
}

func (fixture localCommitFixture) write(name, content string) {
	fixture.test.Helper()
	file, openErr := os.Create(filepath.Join(fixture.repository, name))
	require.NoError(fixture.test, openErr)
	_, writeErr := io.WriteString(file, content)
	require.NoError(fixture.test, errors.Join(writeErr, file.Close()))
}

func TestCommitPendingWorkOwnsPreparedIndex(t *testing.T) {
	for _, scenario := range []string{"provider_failure", "provider_cancellation", "outside_edit", "outside_stage"} {
		t.Run(scenario, func(t *testing.T) {
			fixture := newLocalCommitFixture(t)
			git, write := fixture.git, fixture.write
			write("plan.txt", "initial\n")
			git("add", "plan.txt")
			git("commit", "-m", "initial")
			head := git("rev-parse", "HEAD")
			write("plan.txt", "staged\n")
			git("add", "plan.txt")
			staged := git("diff", "--cached")
			write("plan.txt", "selected\n")

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			providerErr := errors.New("provider unavailable")
			client := localCommitTestClient(func(_ context.Context, request llm.ChatRequest) (string, error) {
				require.Contains(t, request.Messages[1].Content, "+selected")
				require.Equal(t, staged, git("diff", "--cached"))
				switch scenario {
				case "provider_failure":
					return "", providerErr
				case "provider_cancellation":
					cancel()
					return "", context.Canceled
				case "outside_edit", "outside_stage":
					write("late.txt", "outside work\n")
					if scenario == "outside_stage" {
						git("add", "late.txt")
					}
				}
				return "fix: update the plan", nil
			})
			message, commitErr := CommitPendingWork(ctx, fixture.executor, fixture.repository, client, 0)
			switch scenario {
			case "provider_failure", "provider_cancellation":
				if scenario == "provider_cancellation" {
					providerErr = context.Canceled
				}
				require.ErrorIs(t, commitErr, providerErr)
				require.Equal(t, head, git("rev-parse", "HEAD"))
				require.Equal(t, staged, git("diff", "--cached"))
				require.Contains(t, git("diff"), "+selected")
			case "outside_edit":
				require.NoError(t, commitErr)
				require.Equal(t, "fix: update the plan", message)
				require.Equal(t, "selected\n", git("show", "HEAD:plan.txt"))
				require.Equal(t, "?? late.txt\n", git("status", "--porcelain"))
			case "outside_stage":
				require.ErrorContains(t, commitErr, "index changed")
				require.Equal(t, head, git("rev-parse", "HEAD"))
				require.Contains(t, git("diff", "--cached"), "+outside work")
			}
		})
	}
}

func TestCommitPendingWorkOnUnbornBranch(t *testing.T) {
	for _, scenario := range []string{"staged", "untracked", "branch_alias", "outside_first_commit", "outside_stage", "outside_empty_index", "outside_checkout", "commit_failure"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			fixture := newLocalCommitFixture(t)
			git, write := fixture.git, fixture.write
			write("plan.txt", "staged\n")
			if scenario == "staged" || scenario == "commit_failure" {
				git("add", "plan.txt")
			}
			if scenario == "branch_alias" {
				git("symbolic-ref", "refs/heads/main", "refs/heads/initial")
			}
			write("plan.txt", "selected\n")
			staged := git("diff", "--cached")
			indexPath := filepath.Join(fixture.repository, ".git", "index")
			if scenario == "commit_failure" {
				git("config", "commit.gpgsign", "true")
				git("config", "gpg.program", filepath.Join(fixture.repository, "missing-gpg"))
			}

			providerCalled := false
			client := localCommitTestClient(func(_ context.Context, request llm.ChatRequest) (string, error) {
				providerCalled = true
				require.Contains(t, request.Messages[1].Content, "+selected")
				require.Equal(t, staged, git("diff", "--cached"))
				if staged == "" {
					require.NoFileExists(t, indexPath)
				}
				switch scenario {
				case "outside_first_commit":
					write("outside.txt", "outside work\n")
					git("add", "outside.txt")
					git("commit", "-m", "outside first commit")
				case "outside_stage":
					write("outside.txt", "outside work\n")
					git("add", "outside.txt")
				case "outside_empty_index":
					git("read-tree", "--empty")
					require.FileExists(t, indexPath)
				case "outside_checkout":
					git("symbolic-ref", "HEAD", "refs/heads/other")
				}
				return "feat: add the plan", nil
			})
			message, commitErr := CommitPendingWork(ctx, fixture.executor, fixture.repository, client, 0)
			switch scenario {
			case "staged", "untracked", "branch_alias":
				require.NoError(t, commitErr)
				require.Equal(t, "feat: add the plan", message)
				require.Equal(t, "refs/heads/main\n", git("symbolic-ref", "--no-recurse", "HEAD"))
				if scenario == "branch_alias" {
					require.Equal(t, "refs/heads/initial\n", git("symbolic-ref", "HEAD"))
				}
				require.Equal(t, git("rev-parse", "HEAD"), git("rev-list", "--parents", "-n1", "HEAD"))
				require.Equal(t, "selected\n", git("show", "HEAD:plan.txt"))
				require.Empty(t, git("status", "--porcelain"))
			case "outside_first_commit":
				require.ErrorContains(t, commitErr, "checkout changed")
				require.Equal(t, "outside first commit\n", git("log", "-1", "--format=%s"))
				require.Equal(t, "outside work\n", git("show", "HEAD:outside.txt"))
				require.Equal(t, "?? plan.txt\n", git("status", "--porcelain"))
			case "outside_stage":
				require.ErrorContains(t, commitErr, "index changed")
				require.Contains(t, git("diff", "--cached"), "+outside work")
				require.Equal(t, "A  outside.txt\n?? plan.txt\n", git("status", "--porcelain"))
			case "outside_empty_index":
				require.ErrorContains(t, commitErr, "index changed")
				require.Empty(t, git("diff", "--cached"))
				require.FileExists(t, indexPath)
			case "outside_checkout":
				require.ErrorContains(t, commitErr, "checkout changed")
				require.Equal(t, "refs/heads/other\n", git("symbolic-ref", "HEAD"))
				require.NoFileExists(t, indexPath)
			case "commit_failure":
				require.ErrorContains(t, commitErr, "commit pending work")
				require.ErrorContains(t, commitErr, "failed to sign")
				require.Equal(t, staged, git("diff", "--cached"))
				require.Contains(t, git("diff"), "+selected")
			}
			require.True(t, providerCalled)
			if commitErr != nil && scenario != "outside_first_commit" {
				require.Empty(t, git("for-each-ref", "refs/heads"))
			}
		})
	}
}

func TestCommitPendingWorkOnDetachedHeadWithSplitIndex(t *testing.T) {
	fixture := newLocalCommitFixture(t)
	fixture.git("config", "core.splitIndex", "true")
	fixture.write("plan.txt", "initial\n")
	fixture.git("add", "plan.txt")
	fixture.git("commit", "-m", "initial")
	head := fixture.git("rev-parse", "HEAD")
	fixture.git("switch", "--detach")
	fixture.write("plan.txt", "selected\n")
	fixture.git("add", "plan.txt")
	require.NotEmpty(t, fixture.git("rev-parse", "--shared-index-path"))

	client := localCommitTestClient(func(_ context.Context, request llm.ChatRequest) (string, error) {
		require.Contains(t, request.Messages[1].Content, "+selected")
		return "fix: update the plan", nil
	})
	message, err := CommitPendingWork(context.Background(), fixture.executor, fixture.repository, client, 0)
	require.NoError(t, err)
	require.Equal(t, "fix: update the plan", message)
	require.Equal(t, "HEAD\n", fixture.git("rev-parse", "--abbrev-ref", "HEAD"))
	require.Equal(t, head, fixture.git("rev-parse", "HEAD^"))
	require.Equal(t, head, fixture.git("rev-parse", "main"))
	require.Equal(t, "selected\n", fixture.git("show", "HEAD:plan.txt"))
	require.Empty(t, fixture.git("status", "--porcelain"))
}

func TestCommitPendingWorkRejectsRetargetedSymbolicBranch(t *testing.T) {
	fixture := newLocalCommitFixture(t)
	fixture.write("plan.txt", "initial\n")
	fixture.git("add", "plan.txt")
	fixture.git("commit", "-m", "initial")
	head := fixture.git("rev-parse", "HEAD")
	fixture.git("branch", "first-target")
	fixture.git("branch", "second-target")
	fixture.git("symbolic-ref", "refs/heads/intermediate", "refs/heads/first-target")
	fixture.git("symbolic-ref", "refs/heads/alias", "refs/heads/intermediate")
	fixture.git("symbolic-ref", "HEAD", "refs/heads/alias")
	fixture.write("plan.txt", "selected\n")

	client := localCommitTestClient(func(_ context.Context, _ llm.ChatRequest) (string, error) {
		fixture.git("symbolic-ref", "refs/heads/intermediate", "refs/heads/second-target")
		return "fix: update the plan", nil
	})
	_, err := CommitPendingWork(context.Background(), fixture.executor, fixture.repository, client, 0)
	require.ErrorContains(t, err, "checkout changed")
	require.Equal(t, "refs/heads/second-target\n", fixture.git("symbolic-ref", "HEAD"))
	require.Equal(t, head, fixture.git("rev-parse", "refs/heads/first-target"))
	require.Equal(t, head, fixture.git("rev-parse", "refs/heads/second-target"))
	require.Equal(t, " M plan.txt\n", fixture.git("status", "--porcelain"))
}

func TestCommitPendingWorkPreservesLiteralBranchIdentity(t *testing.T) {
	for _, scenario := range []struct {
		name          string
		branch        string
		outsideBranch string
	}{
		{name: "literal whitespace within the branch", branch: "review\u2009update"},
		{name: "same tip with a different trailing character", branch: "review", outsideBranch: "review\u00a0"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fixture := newLocalCommitFixture(t)
			fixture.write("plan.txt", "initial\n")
			fixture.git("add", "plan.txt")
			fixture.git("commit", "-m", "initial")
			head := fixture.git("rev-parse", "HEAD")
			fixture.git("switch", "-c", scenario.branch)
			if scenario.outsideBranch != "" {
				fixture.git("branch", scenario.outsideBranch)
			}
			fixture.write("plan.txt", "selected\n")

			client := localCommitTestClient(func(_ context.Context, _ llm.ChatRequest) (string, error) {
				if scenario.outsideBranch != "" {
					fixture.git("switch", scenario.outsideBranch)
				}
				return "fix: update the plan", nil
			})
			_, err := CommitPendingWork(t.Context(), fixture.executor, fixture.repository, client, 0)
			if scenario.outsideBranch == "" {
				require.NoError(t, err)
				require.Equal(t, "selected\n", fixture.git("show", "HEAD:plan.txt"))
				return
			}
			require.ErrorContains(t, err, "checkout changed")
			require.Equal(t, "refs/heads/"+scenario.outsideBranch+"\n", fixture.git("symbolic-ref", "HEAD"))
			require.Equal(t, head, fixture.git("rev-parse", "HEAD"))
			require.Equal(t, " M plan.txt\n", fixture.git("status", "--porcelain"))
		})
	}
}

func TestCommitPendingWorkRejectsBrokenUnbornLookingHead(t *testing.T) {
	for _, scenario := range []string{"malformed_ref", "missing_non_branch_target"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("GIT_DEFAULT_REF_FORMAT", "files")
			fixture := newLocalCommitFixture(t)
			fixture.write("plan.txt", "selected\n")
			refFile := filepath.Join(".git", "refs", "heads", "main")
			if scenario == "malformed_ref" {
				fixture.write(refFile, "malformed\n")
			} else {
				fixture.git("symbolic-ref", "refs/heads/main", "refs/tags/missing")
			}
			originalRef, err := os.ReadFile(filepath.Join(fixture.repository, refFile))
			require.NoError(t, err)
			client := localCommitTestClient(func(_ context.Context, _ llm.ChatRequest) (string, error) {
				t.Fatal("called the provider for an unresolved reference")
				return "", nil
			})

			_, err = CommitPendingWork(context.Background(), fixture.executor, fixture.repository, client, 0)
			require.ErrorContains(t, err, "symbolic HEAD target")
			ref, err := os.ReadFile(filepath.Join(fixture.repository, refFile))
			require.NoError(t, err)
			require.Equal(t, originalRef, ref)
			require.NoFileExists(t, filepath.Join(fixture.repository, ".git", "index"))
		})
	}
}

type localCommitInterruptionExecutor struct {
	shared.GitExecutor
	afterCommit func(execshell.CommandDetails) error
}

func (executor localCommitInterruptionExecutor) ExecuteGit(ctx context.Context, details execshell.CommandDetails) (execshell.ExecutionResult, error) {
	result, err := executor.GitExecutor.ExecuteGit(ctx, details)
	if err == nil && details.Arguments[0] == "commit" {
		err = executor.afterCommit(details)
	}
	return result, err
}

func TestCommitPendingWorkPreservesUnbornRecoveryIndex(t *testing.T) {
	for _, scenario := range []string{"interrupted_commit_result", "failed_index_publication"} {
		t.Run(scenario, func(t *testing.T) {
			fixture := newLocalCommitFixture(t)
			fixture.write("plan.txt", "selected\n")
			indexPath := filepath.Join(fixture.repository, ".git", "index")
			var privatePath string
			executor := localCommitInterruptionExecutor{
				GitExecutor: fixture.executor,
				afterCommit: func(details execshell.CommandDetails) error {
					privatePath = details.EnvironmentVariables[gitIndexFileEnvironmentNameConstant]
					if scenario == "interrupted_commit_result" {
						return context.Canceled
					}
					replacement, err := os.MkdirTemp(filepath.Dir(indexPath), "replacement-index-*")
					require.NoError(t, err)
					require.NoError(t, os.Rename(replacement, indexPath))
					return nil
				},
			}
			client := localCommitTestClient(func(_ context.Context, _ llm.ChatRequest) (string, error) {
				return "feat: add the plan", nil
			})

			message, err := CommitPendingWork(context.Background(), executor, fixture.repository, client, 0)
			require.NotEmpty(t, privatePath)
			require.ErrorContains(t, err, privatePath)
			if scenario == "failed_index_publication" {
				require.ErrorContains(t, err, "index publication failed")
				require.Equal(t, "feat: add the plan", message)
			} else {
				require.ErrorIs(t, err, context.Canceled)
				require.ErrorContains(t, err, "checkout changed")
				require.NoFileExists(t, indexPath)
			}
			require.Equal(t, "selected\n", fixture.git("show", "HEAD:plan.txt"))
			require.NoFileExists(t, indexPath+".lock")
			privateIndex, gitErr := fixture.executor.ExecuteGit(context.Background(), execshell.CommandDetails{
				WorkingDirectory:     fixture.repository,
				Arguments:            []string{"ls-files", "--stage"},
				EnvironmentVariables: map[string]string{gitIndexFileEnvironmentNameConstant: privatePath},
			})
			require.NoError(t, gitErr)
			require.Contains(t, privateIndex.StandardOutput, "\tplan.txt\n")
		})
	}
}
