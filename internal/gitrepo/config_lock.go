package gitrepo

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// EditLockedConfig stages an edit of an existing, resolved Git config file.
// The editor must replace the candidate, as git config --file does. Git writers
// are excluded until the candidate is published.
func EditLockedConfig(ctx context.Context, path string, edit func(candidate string) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	parent, name := filepath.Dir(path), filepath.Base(path)
	directory, err := os.OpenRoot(parent)
	if err != nil {
		return fmt.Errorf("open Git config directory %q: %w", parent, err)
	}
	defer directory.Close()

	lock := name + ".lock"
	// Claim Git's lock without changing the original file. Git's config
	// editor replaces the candidate hard link with its own staged contents.
	if err := directory.Link(name, lock); err != nil {
		return fmt.Errorf("lock Git config %q: %w", path, err)
	}
	ownsLock := true
	defer func() {
		if ownsLock {
			if removeErr := directory.Remove(lock); removeErr != nil {
				err = errors.Join(err, fmt.Errorf("release Git config lock %q: %w", path, removeErr))
			}
		}
	}()

	original, err := directory.Lstat(lock)
	if err != nil {
		return fmt.Errorf("read locked Git config %q: %w", path, err)
	}
	if err := verifyLockedConfig(path, original); err != nil {
		return err
	}

	staging := ".gix-config-" + rand.Text()
	if err := directory.Mkdir(staging, 0o700); err != nil {
		return fmt.Errorf("stage Git config %q: %w", path, err)
	}
	defer func() {
		if staging != "" {
			if removeErr := directory.RemoveAll(staging); removeErr != nil {
				err = errors.Join(err, fmt.Errorf("remove Git config staging directory %q: %w", filepath.Join(parent, staging), removeErr))
			}
		}
	}()
	candidate := filepath.Join(staging, name)
	if err := directory.Link(lock, candidate); err != nil {
		return fmt.Errorf("copy Git config into staging directory %q: %w", staging, err)
	}
	if err := edit(filepath.Join(parent, candidate)); err != nil {
		return err
	}

	if err := verifyLockedConfig(path, original); err != nil {
		return err
	}
	if err := directory.Rename(candidate, lock); err != nil {
		return fmt.Errorf("stage Git config update for %q: %w", path, err)
	}
	if err := directory.Remove(staging); err != nil {
		return fmt.Errorf("remove Git config staging directory %q: %w", staging, err)
	}
	staging = ""
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := directory.Rename(lock, name); err != nil {
		return fmt.Errorf("publish Git config %q: %w", path, err)
	}
	ownsLock = false
	return nil
}

func verifyLockedConfig(path string, original os.FileInfo) error {
	current, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("read Git config %q: %w", path, err)
	}
	if !os.SameFile(current, original) {
		return fmt.Errorf("configuration changed while editing %q", path)
	}
	return nil
}
