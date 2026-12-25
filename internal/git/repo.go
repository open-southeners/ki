package git

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// A checkout is a plain work tree: its repository (config, objects, index)
// lives under DataDir/git/repos, never inside the tree. Projects bind-mount
// their checkout into containers, and git runs programs named in a
// repository's config (core.fsmonitor, filters, ...), so a .git inside the
// tree would let a container run commands as the agent. A .git found in the
// tree is never read by git.

// repoDir returns the directory holding the repository of the checkout at
// dir. It is derived from the path, so Move must be used to rename a checkout.
func (c *Client) repoDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("git: checkout path: %w", err)
	}
	sum := sha256.Sum256([]byte(abs))
	return filepath.Join(c.repos, filepath.Base(abs)+"-"+hex.EncodeToString(sum[:8])), nil
}

// inTree returns the options that point git at the repository of the checkout
// at dir.
func (c *Client) inTree(dir string) ([]string, error) {
	repo, err := c.repoDir(dir)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("git: checkout path: %w", err)
	}
	return []string{"--git-dir=" + filepath.Join(repo, ".git"), "--work-tree=" + abs}, nil
}

// Move renames a checkout together with its repository. new must not exist.
func (c *Client) Move(old, new string) error {
	from, err := c.repoDir(old)
	if err != nil {
		return err
	}
	to, err := c.repoDir(new)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(to); err != nil {
		return fmt.Errorf("git: clear repository: %w", err)
	}
	if err := os.Rename(from, to); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("git: move repository: %w", err)
	}
	if err := os.Rename(old, new); err != nil {
		return fmt.Errorf("git: move checkout: %w", err)
	}
	return nil
}

// Remove deletes a checkout and its repository. Neither has to exist.
func (c *Client) Remove(dir string) error {
	repo, err := c.repoDir(dir)
	if err != nil {
		return err
	}
	return errors.Join(os.RemoveAll(dir), os.RemoveAll(repo))
}

// sync makes dir a detached checkout of fetchRef's head, or of commit when
// given (see Checkout).
func (c *Client) sync(ctx context.Context, u URL, auth Auth, dir, fetchRef, commit string) (string, error) {
	repo, err := c.repoDir(dir)
	if err != nil {
		return "", err
	}
	newTree, newRepo := false, false
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		newTree = true
	} else if err != nil {
		return "", fmt.Errorf("git: stat checkout: %w", err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "HEAD")); errors.Is(err, os.ErrNotExist) {
		newRepo = true
	} else if err != nil {
		return "", fmt.Errorf("git: stat repository: %w", err)
	}
	if newTree || newRepo {
		// A repository left over from a deleted checkout describes files that
		// are gone; one whose init was interrupted is unusable.
		if err := os.RemoveAll(repo); err != nil {
			return "", fmt.Errorf("git: clear repository: %w", err)
		}
		if _, err := c.run(ctx, u, auth, "", "init", "--quiet", "--", repo); err != nil {
			return "", err
		}
		newRepo = true
	}
	if newTree {
		if err := os.MkdirAll(dir, 0o777); err != nil { // like git: subject to the umask
			return "", fmt.Errorf("git: create checkout: %w", err)
		}
	}
	previous := ""
	if newRepo && !newTree {
		previous = legacyHead(dir)
	}
	sha, err := c.fetchAndCheckout(ctx, u, auth, dir, fetchRef, commit, previous)
	switch {
	case err != nil && newTree:
		_ = c.Remove(dir)
	case err != nil && newRepo:
		_ = os.RemoveAll(repo) // retry the migration from the start next time
	case err == nil && newRepo:
		// Git ignores a .git in the tree, so failing to delete it (a container
		// may own files in it) is harmless.
		_ = os.RemoveAll(filepath.Join(dir, ".git"))
	}
	return sha, err
}

// legacyHead returns the commit checked out at dir by an agent that still kept
// the repository inside the work tree, or "". The file may have been written
// by a container: only a full object name is accepted, and all it decides is
// which tracked files the next checkout removes from this same tree.
func legacyHead(dir string) string {
	f, err := openNoFollow(filepath.Join(dir, ".git", "HEAD"))
	if err != nil {
		return ""
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(f, 256))
	if err != nil {
		return ""
	}
	if sha := strings.TrimSpace(string(b)); isSHA(sha) {
		return strings.ToLower(sha)
	}
	return ""
}
