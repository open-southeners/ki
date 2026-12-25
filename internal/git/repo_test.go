package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// headOf returns the commit checked out at dir.
func headOf(t testing.TB, c *Client, dir string) string {
	t.Helper()
	out, err := c.run(context.Background(), URL{}, Auth{}, dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func write(t testing.TB, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A container that can write to its checkout must not be able to make the
// agent's git run a program, however it plants the repository config.
func TestPlantedRepositoryConfigIsIgnored(t *testing.T) {
	url, work, _, _, _ := seedRefs(t)
	c := newClient(t, nil)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "co")
	if _, err := c.Checkout(ctx, url, Auth{}, dir, "refs/heads/main", ""); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(dir, ".git")) {
		t.Fatal("the checkout contains a .git")
	}

	marker := filepath.Join(t.TempDir(), "ran")
	gitRun(t, dir, "init", "--quiet")
	cmd := `"touch ` + marker + `; cat"`
	write(t, filepath.Join(dir, ".git", "config"), `[core]
	repositoryformatversion = 0
	fsmonitor = `+cmd+`
	sshCommand = `+cmd+`
	pager = `+cmd+`
	hooksPath = `+dir+`/hooks
[filter "x"]
	smudge = `+cmd+`
	clean = `+cmd+`
	process = `+cmd+`
[log]
	showSignature = true
[gpg]
	program = `+cmd+`
`)
	write(t, filepath.Join(dir, ".gitattributes"), "* filter=x\n")
	write(t, filepath.Join(dir, "hooks", "post-checkout"), "#!/bin/sh\ntouch "+marker+"\n")
	if err := os.Chmod(filepath.Join(dir, "hooks", "post-checkout"), 0o755); err != nil {
		t.Fatal(err)
	}

	next := commit(t, work, "M9", "m9\n")
	gitRun(t, work, "push", "origin", "main")
	got, err := c.Checkout(ctx, url, Auth{}, dir, "refs/heads/main", "")
	if err != nil || got != next {
		t.Fatalf("checkout: %q, %v", got, err)
	}
	if tracked, err := c.IsTracked(ctx, dir, "M9"); err != nil || !tracked {
		t.Errorf("IsTracked = %v, %v", tracked, err)
	}
	if exists(marker) {
		t.Fatal("a program from the planted config ran")
	}
}

// Checkouts made by 1.1.0 and older hold their repository in the tree. The
// first checkout moves away from it without reading its config, removes files
// that are no longer tracked and keeps the project's own.
func TestCheckoutLeavesInTreeRepository(t *testing.T) {
	url, work, _, _, _ := seedRefs(t)
	c := newClient(t, nil)
	dir := filepath.Join(t.TempDir(), "co")
	gitRun(t, filepath.Dir(dir), "clone", "--quiet", url, dir)
	gitRun(t, dir, "checkout", "--quiet", "--detach")
	marker := filepath.Join(t.TempDir(), "ran")
	gitRun(t, dir, "config", "core.fsmonitor", "touch "+marker+"; true")
	write(t, filepath.Join(dir, "uploads", "a"), "user data")

	gitRun(t, work, "rm", "--quiet", "M2")
	next := commit(t, work, "M3", "m3\n")
	gitRun(t, work, "push", "origin", "main")
	os.Remove(marker) // the clone set up above may have run it

	got, err := c.Checkout(context.Background(), url, Auth{}, dir, "refs/heads/main", "")
	if err != nil || got != next {
		t.Fatalf("got %q, %v", got, err)
	}
	if exists(marker) {
		t.Error("a program from the old repository's config ran")
	}
	if exists(filepath.Join(dir, ".git")) || exists(filepath.Join(dir, "M2")) {
		t.Error("the old .git or a file deleted upstream is still there")
	}
	if !exists(filepath.Join(dir, "uploads", "a")) || !exists(filepath.Join(dir, "M3")) {
		t.Error("project data or a new file is missing")
	}
}

func TestLegacyHead(t *testing.T) {
	sha := strings.Repeat("ab", 20)
	for name, tt := range map[string]struct{ content, want string }{
		"detached":   {sha + "\n", sha},
		"branch":     {"ref: refs/heads/main\n", ""},
		"option":     {"--upload-pack=x\n", ""},
		"extra text": {sha + "\nx", ""},
	} {
		dir := t.TempDir()
		write(t, filepath.Join(dir, ".git", "HEAD"), tt.content)
		if got := legacyHead(dir); got != tt.want {
			t.Errorf("%s: got %q, want %q", name, got, tt.want)
		}
	}
	dir := t.TempDir()
	write(t, filepath.Join(dir, "real"), sha)
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../real", filepath.Join(dir, ".git", "HEAD")); err != nil {
		t.Fatal(err)
	}
	if got := legacyHead(dir); got != "" {
		t.Errorf("symlink followed: %q", got)
	}
}

func TestMoveAndRemove(t *testing.T) {
	url, _, mainTip, _, v1 := seedRefs(t)
	c := newClient(t, nil)
	ctx := context.Background()
	base := t.TempDir()
	old, dst := filepath.Join(base, "stage", "checkout"), filepath.Join(base, "app")
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Sync(ctx, url, Auth{}, "main", old); err != nil {
		t.Fatal(err)
	}
	if err := c.Move(old, dst); err != nil {
		t.Fatal(err)
	}
	if exists(old) || headOf(t, c, dst) != mainTip {
		t.Error("the repository did not move with the checkout")
	}
	if got, err := c.Checkout(ctx, url, Auth{}, dst, "refs/heads/main", v1); err != nil || got != v1 {
		t.Errorf("checkout after move: %q, %v", got, err)
	}
	if err := c.Remove(dst); err != nil {
		t.Fatal(err)
	}
	left, err := os.ReadDir(c.repos)
	if err != nil || len(left) != 0 || exists(dst) {
		t.Errorf("left behind: %v, %v", left, err)
	}
	if err := c.Remove(dst); err != nil {
		t.Errorf("removing twice: %v", err)
	}
}
