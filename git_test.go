package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseWorktrees(t *testing.T) {
	out := `worktree /repo
HEAD aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
branch refs/heads/main

worktree /repo-feat
HEAD bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
branch refs/heads/feat
locked

worktree /repo-detached
HEAD cccccccccccccccccccccccccccccccccccccccc
detached

worktree /repo.git
bare
`
	got := parseWorktrees(out)
	want := []item{
		{path: "/repo", head: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", branch: "main", main: true},
		{path: "/repo-feat", head: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", branch: "feat", locked: true},
		{path: "/repo-detached", head: "cccccccccccccccccccccccccccccccccccccccc", detached: true},
		{path: "/repo.git", bare: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseWorktrees:\n got %+v\nwant %+v", got, want)
	}
	if labels := []string{got[1].label(), got[2].label(), got[3].label()}; !reflect.DeepEqual(labels, []string{"feat", "(detached ccccccc)", "(bare)"}) {
		t.Errorf("labels = %q", labels)
	}
}

func TestParseWorktreesEmpty(t *testing.T) {
	if got := parseWorktrees(""); got != nil {
		t.Errorf("parseWorktrees(\"\") = %+v, want nil", got)
	}
}

func TestSafeAndReasons(t *testing.T) {
	tests := []struct {
		name string
		it   item
		safe bool
		why  []string
	}{
		{"clean", item{path: "/x", branch: "x"}, true, nil},
		{"main", item{main: true}, false, []string{"main worktree"}},
		{"current", item{current: true}, false, []string{"current"}},
		{"dirty and unpushed", item{dirty: true, unpushed: 2}, false, []string{"uncommitted changes", "2 unpushed commit(s)"}},
		{"locked", item{locked: true}, false, []string{"locked"}},
		{"squash-merged", item{isBranch: true, branch: "x", unpushed: 3, merged: true}, true, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.it.safe(); got != tt.safe {
				t.Errorf("safe() = %v, want %v", got, tt.safe)
			}
			if got := tt.it.reasons(); !reflect.DeepEqual(got, tt.why) {
				t.Errorf("reasons() = %v, want %v", got, tt.why)
			}
		})
	}
}

func TestWorktreePathFor(t *testing.T) {
	t.Setenv("SWT_WORKTREE_DIR", "")
	if got, want := worktreePathFor("/code/repo", "feat/x y"), "/code/repo-feat-x-y"; got != want {
		t.Errorf("default dir: got %q, want %q", got, want)
	}
	t.Setenv("SWT_WORKTREE_DIR", "/wt")
	if got, want := worktreePathFor("/code/repo", "feat/x"), "/wt/feat-x"; got != want {
		t.Errorf("SWT_WORKTREE_DIR: got %q, want %q", got, want)
	}
}

func TestRemoveArgs(t *testing.T) {
	wt := item{path: "/code/repo-feat", branch: "feat"}
	br := item{isBranch: true, branch: "feat"}
	tests := []struct {
		it    item
		force bool
		want  []string
	}{
		{wt, false, []string{"worktree", "remove", "/code/repo-feat"}},
		{wt, true, []string{"worktree", "remove", "--force", "/code/repo-feat"}},
		{br, false, []string{"branch", "-d", "feat"}},
		{br, true, []string{"branch", "-D", "feat"}},
		{item{isBranch: true, branch: "feat", merged: true}, false, []string{"branch", "-D", "feat"}},
	}
	for _, tt := range tests {
		if got := removeArgs(tt.it, tt.force); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("removeArgs(%+v, %v) = %v, want %v", tt.it, tt.force, got, tt.want)
		}
	}
}

// TestList runs against a real throwaway repo with one extra worktree,
// one dirty worktree and one branch without a worktree.
func TestList(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	must := func(dir string, args ...string) {
		t.Helper()
		if out, err := git(dir, args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	must(root, "init", "-q", "-b", "main", repo)
	must(repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init")
	must(repo, "branch", "spare")
	must(repo, "worktree", "add", "-q", filepath.Join(root, "repo-clean"), "-b", "clean")
	must(repo, "worktree", "add", "-q", filepath.Join(root, "repo-dirty"), "-b", "dirty")
	if err := os.WriteFile(filepath.Join(root, "repo-dirty", "x"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	items, err := list(repo)
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]item{}
	for _, it := range items {
		byKey[it.label()] = it
	}
	if !byKey["main"].main || !byKey["main"].current {
		t.Errorf("main = %+v, want main and current", byKey["main"])
	}
	if it := byKey["clean"]; it.dirty || it.unpushed != 1 || it.isBranch {
		t.Errorf("clean = %+v, want clean worktree with 1 unpushed commit", it)
	}
	if it := byKey["dirty"]; !it.dirty {
		t.Errorf("dirty = %+v, want dirty", it)
	}
	if it := byKey["spare"]; !it.isBranch || it.unpushed != 1 {
		t.Errorf("spare = %+v, want branch with 1 unpushed commit", it)
	}
	if got := []string{items[0].label(), items[len(items)-1].label()}; got[0] != "main" || got[1] != "spare" {
		t.Errorf("order: first %q last %q, want main first and the branch last", got[0], got[1])
	}
}

// TestListSquashMerged checks a branch squash-merged into origin/HEAD is safe,
// while one with work not on the remote stays unsafe.
func TestListSquashMerged(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := filepath.Join(t.TempDir(), "repo")
	must := func(args ...string) {
		t.Helper()
		if out, err := git(repo, args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	commit := func(file string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, file), []byte(file), 0o644); err != nil {
			t.Fatal(err)
		}
		must("add", file)
		must("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", file)
	}
	if out, err := git(filepath.Dir(repo), "init", "-q", "-b", "main", repo); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	commit("init")
	must("checkout", "-q", "-b", "feat")
	commit("a")
	commit("b")
	must("checkout", "-q", "-b", "wip", "main")
	commit("c")
	must("checkout", "-q", "main")
	must("merge", "-q", "--squash", "feat")
	must("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "squash feat")
	must("update-ref", "refs/remotes/origin/main", "main")
	must("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	items, err := list(repo)
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]item{}
	for _, it := range items {
		byKey[it.label()] = it
	}
	if it := byKey["feat"]; !it.merged || it.unpushed != 2 || !it.safe() {
		t.Errorf("feat = %+v, want squash-merged and safe with 2 unpushed", it)
	}
	if it := byKey["wip"]; it.merged || it.safe() {
		t.Errorf("wip = %+v, want unmerged and unsafe", it)
	}
}
