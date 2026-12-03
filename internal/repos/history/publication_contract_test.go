package history

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tyemirov/gix/internal/execshell"
)

func TestHistoryPublicationReportsChangedRefsAfterRejection(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, scenario := range []struct {
		name              string
		hiddenRef         string
		branchesPublished bool
	}{
		{name: "one branch rejection stops tag publication", hiddenRef: "refs/heads/review"},
		{name: "one tag rejection preserves branch completion", hiddenRef: "refs/tags/review", branchesPublished: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root := t.TempDir()
			local := filepath.Join(root, "local")
			remote := filepath.Join(root, "remote.git")
			git, err := execshell.NewShellExecutor(zap.NewNop(), execshell.NewOSCommandRunner(), false)
			require.NoError(t, err)
			runGit := func(directory string, arguments ...string) string {
				t.Helper()
				result, err := git.ExecuteGit(t.Context(), execshell.CommandDetails{WorkingDirectory: directory, Arguments: arguments})
				require.NoError(t, err)
				return strings.TrimSuffix(result.StandardOutput, "\n")
			}
			runGit(root, "init", "--bare", remote)
			runGit(root, "init", "--initial-branch=main", local)
			runGit(local, "config", "user.name", "Test User")
			runGit(local, "config", "user.email", "test@example.com")
			runGit(local, "commit", "--allow-empty", "-m", "initial")
			initialOID := runGit(local, "rev-parse", "HEAD")
			runGit(local, "branch", "review")
			runGit(local, "tag", "accepted")
			runGit(local, "tag", "review")
			runGit(local, "remote", "add", "origin", remote)
			runGit(local, "push", "origin", "refs/heads/main", "refs/heads/review", "refs/tags/accepted", "refs/tags/review")
			runGit(local, "config", "push.followTags", "true")
			runGit(local, "commit", "--allow-empty", "-m", "rewritten")
			rewrittenOID := runGit(local, "rev-parse", "HEAD")
			runGit(local, "update-ref", "refs/heads/review", rewrittenOID)
			runGit(local, "update-ref", "refs/tags/accepted", rewrittenOID)
			runGit(local, "update-ref", "refs/tags/review", rewrittenOID)
			runGit(local, "tag", "-a", "follow-only", "-m", "annotated tag that could follow the branch push")
			runGit(remote, "config", "receive.hideRefs", scenario.hiddenRef)

			executor := NewExecutor(Dependencies{GitExecutor: git})
			err = executor.forcePush(t.Context(), local, "origin", remote)
			var partial PublicationError
			require.ErrorAs(t, err, &partial)
			var rejected execshell.CommandFailedError
			require.ErrorAs(t, err, &rejected)
			require.Contains(t, rejected.Result.StandardOutput, "deny updating a hidden ref")
			require.Equal(t, scenario.branchesPublished, partial.BranchesPublished)
			require.False(t, partial.TagsPublished)

			require.ErrorContains(t, err, "confirmed_changed_refs=")
			require.NotContains(t, err.Error(), "Git did not confirm", "Git reported a complete ref rejection")
			require.Equal(t, initialOID, runGit(remote, "rev-parse", scenario.hiddenRef))
			if scenario.branchesPublished {
				require.Equal(t, rewrittenOID, runGit(remote, "rev-parse", "refs/heads/main"))
				require.Equal(t, rewrittenOID, runGit(remote, "rev-parse", "refs/heads/review"))
			} else {
				require.Equal(t, initialOID, runGit(remote, "rev-parse", "refs/tags/accepted"))
				require.Equal(t, initialOID, runGit(remote, "rev-parse", "refs/tags/review"))
				require.Empty(t, runGit(remote, "tag", "--list", "follow-only"))
			}
			var changedRefs []string
			for _, reference := range []string{"refs/heads/main", "refs/heads/review", "refs/tags/accepted", "refs/tags/review"} {
				currentOID := runGit(remote, "rev-parse", reference)
				if currentOID != initialOID {
					require.Equal(t, rewrittenOID, currentOID)
					changedRefs = append(changedRefs, reference)
				}
			}
			if runGit(remote, "tag", "--list", "follow-only") != "" {
				require.Contains(t, rejected.Result.StandardOutput, "*\trefs/tags/follow-only:refs/tags/follow-only\t", "the branch push must not publish the tag")
				require.Equal(t, runGit(local, "rev-parse", "refs/tags/follow-only"), runGit(remote, "rev-parse", "refs/tags/follow-only"))
				changedRefs = append(changedRefs, "refs/tags/follow-only")
			}
			require.ElementsMatch(t, changedRefs, partial.ConfirmedChangedRefs)
		})
	}
}
