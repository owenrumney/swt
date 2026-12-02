package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

const shellInit = `# swt: add to your ~/.zshrc or ~/.bashrc
#   eval "$(swt --init)"
swt() {
  local dest
  dest="$(command swt "$@")" || return $?
  [ -n "$dest" ] && cd "$dest"
}
`

const help = `swt: pick a git worktree or branch to switch to, or delete one.

Usage: swt                     open the picker
       swt --init              print shell wrapper (eval it so swt can cd)
       swt -a [dir]            delete every safe worktree and branch in the repo
       swt -r -a [dir]         do that for each git repo directly under dir

Flags: -a, --auto       delete what is safe, no picker
       -r, --recursive  with --auto: walk dir's immediate children

Env:   SWT_WORKTREE_DIR  where new worktrees are created (default: next to the main worktree)
`

func main() {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "--init", "init":
			fmt.Print(shellInit)
			return
		case "-h", "--help":
			fmt.Print(help)
			return
		}
	}
	var auto, recursive bool
	var dir string
	for _, a := range os.Args[1:] {
		switch a {
		case "-a", "--auto":
			auto = true
		case "-r", "--recursive":
			recursive = true
		default:
			if strings.HasPrefix(a, "-") || dir != "" {
				fmt.Fprint(os.Stderr, help)
				os.Exit(2)
			}
			dir = a
		}
	}
	if (recursive || dir != "") && !auto {
		fmt.Fprint(os.Stderr, help)
		os.Exit(2)
	}

	cwd, err := os.Getwd()
	if err != nil {
		die(err)
	}
	if auto {
		if dir == "" {
			dir = cwd
		}
		if dir, err = filepath.Abs(dir); err != nil {
			die(err)
		}
		// Report on stderr: the shell wrapper cds into whatever is on stdout.
		run := autoClean
		if recursive {
			run = autoCleanChildren
		}
		if !run(os.Stderr, dir) {
			os.Exit(1)
		}
		return
	}
	if _, err := git(cwd, "rev-parse", "--git-dir"); err != nil {
		die(errors.New("not a git repository"))
	}
	items, err := list(cwd)
	if err != nil {
		die(err)
	}

	// The TUI draws on stderr so stdout carries only the chosen path for the shell wrapper.
	final, err := tea.NewProgram(newModel(cwd, items), tea.WithOutput(os.Stderr)).Run()
	if err != nil {
		die(err)
	}
	if sel := final.(model).selected; sel != "" {
		fmt.Println(sel)
	}
}

func die(err error) {
	fmt.Fprintln(os.Stderr, "swt:", err)
	os.Exit(1)
}
