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
	"github.com/tyemirov/utils/llm"
)

type localCommitTestClient func(context.Context, llm.ChatRequest) (string, error)

func (client localCommitTestClient) Chat(ctx context.Context, request llm.ChatRequest) (string, error) {
	return client(ctx, request)
}

func TestCommitPendingWorkOwnsPreparedIndex(t *testing.T) {
	for _, scenario := range []string{"provider_failure", "provider_cancellation", "outside_edit", "outside_stage"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
			repository := t.TempDir()
			executor, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
			require.NoError(t, err)
			git := func(arguments ...string) string {
				t.Helper()
				result, gitErr := executor.ExecuteGit(context.Background(), execshell.CommandDetails{
					WorkingDirectory: repository, Arguments: arguments,
				})
				require.NoError(t, gitErr)
				return result.StandardOutput
			}
			write := func(name, content string) {
				t.Helper()
				file, openErr := os.Create(filepath.Join(repository, name))
				require.NoError(t, openErr)
				_, writeErr := io.WriteString(file, content)
				require.NoError(t, errors.Join(writeErr, file.Close()))
			}
			git("init", "--initial-branch=main")
			git("config", "user.name", "Gix Test")
			git("config", "user.email", "gix-test@example.invalid")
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
			message, commitErr := CommitPendingWork(ctx, executor, repository, client, 0)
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
