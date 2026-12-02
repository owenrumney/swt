package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// autoClean deletes every safe worktree and branch in the repo at dir, plus the
// branch of each removed worktree. It returns false if any delete failed.
func autoClean(w io.Writer, dir string) bool {
	// Drop worktrees whose folder is already gone, so they are not reported as failures.
	if out, err := git(dir, "worktree", "prune"); err != nil {
		logf(w, "%s: %s\n", dir, out)
		return false
	}
	items, err := list(dir)
	if err != nil {
		logf(w, "%s: %v\n", dir, err)
		return false
	}
	here := shellWorktree()
	def, err := git(dir, "rev-parse", "--abbrev-ref", "origin/HEAD")
	if err != nil {
		def = ""
	}
	def = strings.TrimPrefix(def, "origin/")
	// In a bare repo the main entry's HEAD names the default branch, checked out nowhere.
	head, err := git(items[0].path, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		head = ""
	}

	logf(w, "%s\n", dir)
	ok := true
	del := func(it item) bool {
		// safe() already checked nothing is lost; -d would also demand a merge into HEAD.
		if out, err := git(dir, removeArgs(it, it.isBranch)...); err != nil {
			logf(w, "  failed %s: %s\n", describe(it), out)
			ok = false
			return false
		}
		logf(w, "  deleted %s\n", describe(it))
		return true
	}
	for _, it := range items {
		switch {
		case it.protectedReason() != "", it.isBranch && (it.branch == def || it.branch == head):
		case here != "" && evalPath(it.path) == here:
			logf(w, "  kept %s: your shell is in it\n", describe(it))
		case !it.safe():
			logf(w, "  kept %s: %s\n", describe(it), strings.Join(it.reasons(), ", "))
		default:
			// The branch tip is the worktree's HEAD, so it passed the same checks.
			if del(it) && !it.isBranch && it.branch != "" {
				del(item{isBranch: true, branch: it.branch})
			}
		}
	}
	return ok
}

// autoCleanChildren runs autoClean once per git repo whose main worktree is
// one of root's immediate subdirectories. It returns false if any repo failed.
func autoCleanChildren(w io.Writer, root string) bool {
	entries, err := os.ReadDir(root)
	if err != nil {
		logf(w, "%s: %v\n", root, err)
		return false
	}
	root = evalPath(root)
	seen := map[string]bool{}
	ok := true
	for _, e := range entries {
		dir := filepath.Join(root, e.Name())
		// Also skips worktrees an earlier repo's clean removed.
		if !e.IsDir() || !isRepoRoot(dir) {
			continue
		}
		out, err := git(dir, "worktree", "list", "--porcelain")
		wts := parseWorktrees(out)
		if err != nil || len(wts) == 0 {
			logf(w, "%s: %s\n", dir, out)
			ok = false
			continue
		}
		main := evalPath(wts[0].path)
		if seen[main] {
			continue
		}
		seen[main] = true
		if filepath.Dir(main) != root {
			logf(w, "%s\n  skipped: main worktree %s is outside %s\n", dir, main, root)
			continue
		}
		// Run from the main worktree so a linked one is not protected as "current".
		ok = autoClean(w, main) && ok
	}
	if len(seen) == 0 {
		logf(w, "%s: no git repos found\n", root)
	}
	return ok
}

// isRepoRoot reports whether dir is the top of a git worktree, not just a
// folder inside one.
func isRepoRoot(dir string) bool {
	top, err := git(dir, "rev-parse", "--show-toplevel")
	return err == nil && evalPath(top) != "" && evalPath(top) == evalPath(dir)
}

// shellWorktree is the worktree the process was started in, or "".
func shellWorktree() string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	top, err := git(cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return ""
	}
	return evalPath(top)
}

// evalPath resolves symlinks, or returns "" if p cannot be resolved.
func evalPath(p string) string {
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return ""
	}
	return r
}

func logf(w io.Writer, format string, a ...any) {
	_, _ = fmt.Fprintf(w, format, a...)
}

func describe(it item) string {
	if it.isBranch {
		return "branch " + it.branch
	}
	return "worktree " + it.path
}
