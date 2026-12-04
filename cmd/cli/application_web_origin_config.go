package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tyemirov/gix/internal/execshell"
	"github.com/tyemirov/gix/internal/gitrepo"
)

type webOriginReview struct {
	configPath   string
	configured   string
	effective    []string
	sharedOrigin bool
}

func resolveWebOriginConfigPath(checkout reviewedCheckout) (string, error) {
	path, err := filepath.EvalSymlinks(filepath.Join(checkout.commonDir, "config"))
	if err != nil {
		return "", fmt.Errorf("resolve Git config at %q: %w", checkout.path, err)
	}
	return path, nil
}

func (manager *webOriginManager) setReviewedOrigin(ctx context.Context, path, target string) error {
	review := manager.review
	return gitrepo.EditLockedConfig(ctx, review.configPath, func(candidate string) error {
		if err := manager.verifyOriginReview(ctx, path, target); err != nil {
			return err
		}
		if _, err := manager.git.ExecuteGit(ctx, execshell.CommandDetails{
			Arguments: []string{
				"config", "--file", candidate, "--no-includes", "--fixed-value",
				"--replace-all", originFetchURLSetting, target, review.effective[0],
			},
			WorkingDirectory: path,
		}); err != nil {
			return fmt.Errorf("update reviewed origin at %q: %w", path, err)
		}

		result, err := manager.git.ExecuteGit(ctx, execshell.CommandDetails{
			Arguments:        []string{"config", "--file", candidate, "--no-includes", "--null", "--get-all", originFetchURLSetting},
			WorkingDirectory: path,
		})
		if err != nil {
			return fmt.Errorf("check staged origin at %q: %w", path, err)
		}
		_, secondary, _ := strings.Cut(review.configured, "\x00")
		if result.StandardOutput != target+"\x00"+secondary {
			return errors.New("the Git config edit did not preserve the reviewed fetch URL order")
		}

		// Worktree registration and URL rewriting outside this config can
		// change independently of its lock.
		return manager.verifyOriginReview(ctx, path, target)
	})
}

func (manager *webOriginManager) verifyOriginReview(ctx context.Context, path, target string) error {
	if err := verifyReviewedCheckout(ctx, manager.git, manager.checkout, path); err != nil {
		return err
	}
	review := manager.review
	if configPath, err := resolveWebOriginConfigPath(manager.checkout); err != nil || configPath != review.configPath {
		return errWebOriginChanged
	}
	effective, err := readWebOriginURLs(ctx, manager.git, path)
	if err != nil || !slices.Equal(effective, review.effective) {
		return errWebOriginChanged
	}
	actual, err := reviewedOriginConfiguration(ctx, manager.git, path, effective, target)
	if err != nil || actual != review.configured {
		return errWebOriginChanged
	}
	shared, err := checkoutHasLinkedWorktrees(manager.checkout)
	if err != nil {
		return err
	}
	if shared && !review.sharedOrigin {
		return errors.New("origin is now shared with a linked checkout. Prepare a new preview")
	}
	return nil
}
