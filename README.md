# swt

Tiny git worktree switcher. Run `swt` inside any git repo, pick a worktree or branch, go.



[swt](https://github.com/user-attachments/assets/44d3d3e5-7218-4691-99e5-cf53bd9b5519)




```
worktrees
> ● main        ~/code/foo            [main worktree, current]
  ● feature-x   ~/code/foo-feature-x
  ● wip         ~/code/foo-wip        [uncommitted changes]
  ● old         ~/code/foo-old        [2 unpushed commit(s)]

branches  (no worktree yet; switch creates one)
  ● hotfix
  ● spike                             [3 unpushed commit(s)]

● safe to delete  ● unsafe  ● main/current
s/enter switch  space mark  a mark all safe  d delete  f force delete  r reload  q quit
```

## Keys

| key         | action                                                                            |
| ----------- | --------------------------------------------------------------------------------- |
| `s`/`enter` | switch to the worktree (cd). On a branch: create a worktree for it, then cd       |
| `space`     | mark/unmark the row for bulk delete (moves down one)                              |
| `a`         | mark every safe row, or clear all marks                                           |
| `d`         | delete worktree (`git worktree remove`) or branch (`git branch -d`), only if safe |
| `f`         | force delete (`--force` / `-D`), with a y/N confirm                               |
| `r`         | reload                                                                            |
| `q`/`esc`   | quit                                                                              |

With rows marked, `d` and `f` apply to all of them. `d` skips unsafe ones and says how many it skipped.

The list scrolls to fit the terminal, with `↑ n more` / `↓ n more` indicators.

Green dot = safe to delete. Orange = would lose work (reason shown). Grey = main or current worktree, never deletable from here.

"Unpushed" means commits on that worktree or branch that are not on any remote branch. Safe = clean, nothing unpushed, not locked, not main or current.

A branch whose changes were squash-merged into `origin/HEAD` counts as safe even though its own commits were never pushed, and `d` deletes it with `git branch -D`. This needs `origin/HEAD` set; run `git remote set-head origin -a` if it isn't.

## Auto clean

```sh
swt --auto                      # delete every safe worktree and branch in this repo
swt -r -a ~/code/owenrumney     # the same, for each git repo directly under that folder
```

No picker. Only safe items go (same rules as `d`); a removed worktree's branch is deleted with it. The `origin/HEAD` branch and the worktree your shell is in are always kept. Each repo is cleaned once, from its main worktree, however many of its worktrees sit in the folder; a repo whose main worktree is not directly in the folder is skipped. Folders that are not a repo root are skipped. The report goes to stderr; exit code is 1 if any delete failed.

New worktrees are created next to the main worktree as `<repo>-<branch>`. Set `SWT_WORKTREE_DIR` to put them somewhere else.

## Install

```sh
go install github.com/owenrumney/swt@latest
```

A process can't `cd` its parent shell, so add the wrapper to `~/.zshrc` (or `~/.bashrc`):

```sh
eval "$(swt --init)"
```

The TUI draws on stderr; the chosen path is printed on stdout, which the wrapper `cd`s into.
