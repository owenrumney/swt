package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// item is a row in the picker: either an existing worktree or a local branch
// that has no worktree yet.
type item struct {
	isBranch bool

	path     string // worktree path; "" for branches
	head     string
	branch   string // short branch name; "" if detached
	bare     bool
	detached bool
	locked   bool
	main     bool // first worktree entry; cannot be removed
	current  bool // the worktree swt was invoked from

	dirty    bool // uncommitted changes, tracked or untracked
	unpushed int  // commits on HEAD not on any remote branch
	merged   bool // squash-merged into the remote default branch, so unpushed commits are not lost
}

// protectedReason is why the item can never be removed or marked from swt,
// or "" if it can.
func (it item) protectedReason() string {
	switch {
	case it.main:
		return "main"
	case it.current:
		return "current"
	}
	return ""
}

func (it item) safe() bool {
	return it.protectedReason() == "" && !it.locked && !it.dirty && (it.unpushed == 0 || it.merged)
}

// reasons lists why the item is not safe to delete.
func (it item) reasons() []string {
	var r []string
	if it.main {
		r = append(r, "main worktree")
	}
	if it.current {
		r = append(r, "current")
	}
	if it.locked {
		r = append(r, "locked")
	}
	if it.dirty {
		r = append(r, "uncommitted changes")
	}
	if it.unpushed > 0 && !it.merged {
		r = append(r, fmt.Sprintf("%d unpushed commit(s)", it.unpushed))
	}
	return r
}

func (it item) key() string {
	if it.isBranch {
		return "branch:" + it.branch
	}
	return it.path
}

func (it item) label() string {
	switch {
	case it.bare:
		return "(bare)"
	case it.detached:
		return "(detached " + short(it.head) + ")"
	}
	return it.branch
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// parseWorktrees reads the output of `git worktree list --porcelain`.
// The first entry is always the main worktree.
func parseWorktrees(out string) []item {
	var items []item
	for _, line := range strings.Split(out, "\n") {
		if p, ok := strings.CutPrefix(line, "worktree "); ok {
			items = append(items, item{path: p, main: len(items) == 0})
			continue
		}
		if len(items) == 0 {
			continue
		}
		w := &items[len(items)-1]
		switch {
		case strings.HasPrefix(line, "HEAD "):
			w.head = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch "):
			w.branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		case line == "bare":
			w.bare = true
		case line == "detached":
			w.detached = true
		case strings.HasPrefix(line, "locked"):
			w.locked = true
		}
	}
	return items
}

// list returns worktrees first, then local branches with no worktree, each
// with the safety checks filled in.
func list(cwd string) ([]item, error) {
	out, err := git(cwd, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, errors.New(out)
	}
	items := parseWorktrees(out)

	cur, _ := git(cwd, "rev-parse", "--show-toplevel")
	cur, _ = filepath.EvalSymlinks(cur)
	checkedOut := map[string]bool{}
	for i := range items {
		p, _ := filepath.EvalSymlinks(items[i].path)
		items[i].current = p == cur
		checkedOut[items[i].branch] = true
	}

	if bs, err := git(cwd, "for-each-ref", "--format=%(refname:short)", "refs/heads/"); err == nil && bs != "" {
		for _, b := range strings.Split(bs, "\n") {
			if !checkedOut[b] {
				items = append(items, item{isBranch: true, branch: b})
			}
		}
	}

	// "" when origin/HEAD is not set; squash-merge detection is then skipped.
	base, err := git(cwd, "rev-parse", "--abbrev-ref", "origin/HEAD")
	if err != nil {
		base = ""
	}

	// git status can be slow on big trees, so check every item concurrently.
	var wg sync.WaitGroup
	for i := range items {
		if items[i].bare {
			continue
		}
		wg.Go(func() { items[i].check(cwd, base) })
	}
	wg.Wait()
	return items, nil
}

// check fills in dirty, unpushed and merged.
func (it *item) check(cwd, base string) {
	dir, rev := cwd, it.branch
	if !it.isBranch {
		dir, rev = it.path, "HEAD"
		st, _ := git(dir, "status", "--porcelain")
		it.dirty = st != ""
	}
	it.unpushed = countUnpushed(dir, rev)
	if it.unpushed > 0 && base != "" {
		it.merged = squashMerged(dir, rev, base)
	}
}

// countUnpushed counts commits reachable from rev that are on no remote branch.
func countUnpushed(dir, rev string) int {
	out, _ := git(dir, "rev-list", "--count", rev, "--not", "--remotes")
	n, _ := strconv.Atoi(out)
	return n
}

// squashMerged reports whether rev's combined diff from its merge-base with base
// already exists as a commit on base. It squashes rev into one dangling commit
// and asks git cherry whether base holds an equivalent patch.
func squashMerged(dir, rev, base string) bool {
	mb, err := git(dir, "merge-base", base, rev)
	if err != nil {
		return false
	}
	c, err := git(dir, "-c", "user.name=swt", "-c", "user.email=swt@localhost",
		"commit-tree", rev+"^{tree}", "-p", mb, "-m", "swt squash check")
	if err != nil {
		return false
	}
	out, err := git(dir, "cherry", base, c)
	return err == nil && strings.HasPrefix(out, "-")
}

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// worktreePathFor picks where a new worktree for branch goes:
// $SWT_WORKTREE_DIR/<branch> if set, else <parent of main worktree>/<repo>-<branch>.
func worktreePathFor(mainPath, branch string) string {
	name := unsafeChars.ReplaceAllString(branch, "-")
	if dir := os.Getenv("SWT_WORKTREE_DIR"); dir != "" {
		return filepath.Join(dir, name)
	}
	return filepath.Join(filepath.Dir(mainPath), filepath.Base(mainPath)+"-"+name)
}

// removeArgs is the git command that deletes it.
func removeArgs(it item, force bool) []string {
	if it.isBranch {
		// git branch -d refuses squash-merged branches; they are already checked safe.
		flag := "-d"
		if force || it.merged {
			flag = "-D"
		}
		return []string{"branch", flag, it.branch}
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	return append(args, it.path)
}
