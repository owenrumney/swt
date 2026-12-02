package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestAutoCleanChildren builds a folder of repos and checks only safe work goes.
// "a-linked" sorts before its main worktree "repo" so the walk meets it first.
func TestAutoCleanChildren(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	elsewhere := t.TempDir()
	repo := filepath.Join(root, "repo")
	must := func(dir string, args ...string) {
		t.Helper()
		if out, err := git(dir, args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	commit := func() {
		must(repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "c")
	}
	must(root, "init", "-q", "-b", "main", repo)
	commit()
	must(repo, "update-ref", "refs/remotes/origin/main", "main")
	must(repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	must(repo, "worktree", "add", "-q", filepath.Join(root, "a-linked"), "-b", "linked")
	must(repo, "worktree", "add", "-q", filepath.Join(root, "repo-dirty"), "-b", "dirty")
	must(repo, "worktree", "add", "-q", filepath.Join(root, "repo-gone"), "-b", "gone")
	must(repo, "worktree", "add", "-q", filepath.Join(root, "repo-here"), "-b", "here")
	must(repo, "worktree", "add", "-q", filepath.Join(elsewhere, "outside"), "-b", "outside")
	if err := os.WriteFile(filepath.Join(root, "repo-dirty", "x"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "repo-gone")); err != nil {
		t.Fatal(err)
	}
	// Pushed but unmerged and with no upstream: git branch -d would refuse it.
	must(repo, "checkout", "-q", "-b", "feature")
	commit()
	must(repo, "update-ref", "refs/remotes/origin/feature", "feature")
	// Leaves the default branch with no worktree, level with origin.
	must(repo, "checkout", "-q", "-b", "wip", "main")
	commit()
	if err := os.Mkdir(filepath.Join(root, "plain"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(root, "repo-here"))

	var out bytes.Buffer
	if !autoCleanChildren(&out, elsewhere) {
		t.Fatalf("autoCleanChildren(elsewhere) failed:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "outside")); err != nil {
		t.Errorf("outside worktree removed though its repo is not under the root: %v", err)
	}

	out.Reset()
	if !autoCleanChildren(&out, root) {
		t.Fatalf("autoCleanChildren failed:\n%s", out.String())
	}
	for name, want := range map[string]bool{"a-linked": false, "repo-dirty": true, "repo-here": true} {
		_, err := os.Stat(filepath.Join(root, name))
		if got := err == nil; got != want {
			t.Errorf("%s exists = %v, want %v\n%s", name, got, want, out.String())
		}
	}
	branches, _ := git(repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/")
	if want := "dirty\nhere\nmain\nwip"; branches != want {
		t.Errorf("branches = %q, want %q\n%s", branches, want, out.String())
	}
	if n := bytes.Count(out.Bytes(), []byte(evalPath(repo)+"\n")); n != 1 {
		t.Errorf("repo cleaned %d times, want 1:\n%s", n, out.String())
	}
}

// TestAutoCleanBareKeepsDefault checks a bare repo with no origin/HEAD keeps the
// branch its HEAD names, while other pushed branches still go.
func TestAutoCleanBareKeepsDefault(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	src, bare := filepath.Join(root, "src"), filepath.Join(root, "repo.git")
	must := func(dir string, args ...string) {
		t.Helper()
		if out, err := git(dir, args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	must(root, "init", "-q", "-b", "main", src)
	must(src, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "c")
	must(root, "clone", "-q", "--bare", src, bare)
	must(bare, "update-ref", "refs/remotes/origin/main", "main")
	must(bare, "branch", "spare")
	must(bare, "worktree", "add", "-q", filepath.Join(root, "wt"), "-b", "feat")

	var out bytes.Buffer
	if !autoClean(&out, bare) {
		t.Fatalf("autoClean failed:\n%s", out.String())
	}
	branches, _ := git(bare, "for-each-ref", "--format=%(refname:short)", "refs/heads/")
	if branches != "main" {
		t.Errorf("branches = %q, want only main\n%s", branches, out.String())
	}
}
