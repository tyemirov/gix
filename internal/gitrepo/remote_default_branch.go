package gitrepo

import (
	"context"
	"fmt"
	"strings"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/repos/shared"
)

const remoteHeadBranchPrefix = "ref: refs/heads/"

// ResolveRemoteDefaultBranch reads the branch named by the remote's symbolic HEAD.
func ResolveRemoteDefaultBranch(ctx context.Context, executor shared.GitExecutor, repositoryPath string, remoteName string) (string, error) {
	result, err := executor.ExecuteGit(ctx, execshell.CommandDetails{
		Arguments:        []string{"ls-remote", "--symref", remoteName, "HEAD"},
		WorkingDirectory: repositoryPath,
	})
	if err != nil {
		return "", fmt.Errorf("resolve default branch for remote %q: %w", remoteName, err)
	}
	for _, line := range strings.Split(result.StandardOutput, "\n") {
		fields := strings.Split(strings.TrimSpace(line), "\t")
		if len(fields) != 2 || fields[1] != "HEAD" || !strings.HasPrefix(fields[0], remoteHeadBranchPrefix) {
			continue
		}
		branch, err := shared.NewBranchName(strings.TrimPrefix(fields[0], remoteHeadBranchPrefix))
		if err != nil {
			return "", fmt.Errorf("resolve default branch for remote %q: %w", remoteName, err)
		}
		return branch.String(), nil
	}
	return "", fmt.Errorf("remote %q did not report a default branch", remoteName)
}
