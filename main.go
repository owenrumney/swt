package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// item is a row in the picker: either an existing worktree or a local branch
// that has no worktree yet.
type item struct {
	isBranch bool

	path     string // worktree path ("" for branches)
	head     string
	branch   string // short branch name, or "" if detached
	bare     bool
	detached bool
	locked   bool
	main     bool // first worktree entry; cannot be removed
	current  bool // the worktree we were invoked from

	dirty    bool // uncommitted changes (tracked or untracked)
	unpushed int  // commits on HEAD not on any remote branch
}

func (it item) safe() bool {
	return !it.main && !it.current && !it.locked && !it.dirty && it.unpushed == 0
}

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
	if it.unpushed > 0 {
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

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// list returns worktrees first, then local branches with no worktree.
func list(cwd string) ([]item, error) {
	out, err := git(cwd, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("%s", out)
	}
	cur, _ := git(cwd, "rev-parse", "--show-toplevel")
	cur, _ = filepath.EvalSymlinks(cur)

	var items []item
	var w *item
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			items = append(items, item{path: strings.TrimPrefix(line, "worktree ")})
			w = &items[len(items)-1]
		case w == nil:
			continue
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
	checkedOut := map[string]bool{}
	for i := range items {
		p, _ := filepath.EvalSymlinks(items[i].path)
		items[i].main = i == 0
		items[i].current = p == cur
		checkedOut[items[i].branch] = true
	}

	// Local branches without a worktree.
	if bs, err := git(cwd, "for-each-ref", "--format=%(refname:short)", "refs/heads/"); err == nil && bs != "" {
		for _, b := range strings.Split(bs, "\n") {
			if !checkedOut[b] {
				items = append(items, item{isBranch: true, branch: b})
			}
		}
	}

	// Safety checks in parallel; git status can be slow on big trees.
	var wg sync.WaitGroup
	for i := range items {
		if items[i].bare {
			continue
		}
		wg.Add(1)
		go func(it *item) {
			defer wg.Done()
			if it.isBranch {
				n, _ := git(cwd, "rev-list", "--count", it.branch, "--not", "--remotes")
				it.unpushed, _ = strconv.Atoi(n)
				return
			}
			st, _ := git(it.path, "status", "--porcelain")
			it.dirty = st != ""
			n, _ := git(it.path, "rev-list", "--count", "HEAD", "--not", "--remotes")
			it.unpushed, _ = strconv.Atoi(n)
		}(&items[i])
	}
	wg.Wait()
	return items, nil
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

// --- TUI ---

var (
	titleStyle  = lipgloss.NewStyle().Bold(true)
	cursorStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("212"))
	branchStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("39"))
	dimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	okStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	warnStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	errStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
)

type model struct {
	cwd       string
	items     []item
	cursor    int
	height    int             // terminal rows; 0 until first WindowSizeMsg
	offset    int             // first visible row
	marked    map[string]bool // bulk selection, keyed by item.key()
	confirm   bool            // awaiting y/n for force delete
	busy      string          // non-empty while a git command runs; shown with spinner
	spin      spinner.Model
	status    string
	statusErr bool
	selected  string // path to switch to; printed on exit
}

type doneMsg struct {
	ok     string // status on success
	out    string // git output (error text on failure)
	err    error
	path   string // if set and ok, switch to this path and quit
	reload bool   // reload even on error (bulk partial failure)
}

type reloadDoneMsg struct {
	items []item
	err   error
}

func newModel(cwd string) model {
	s := spinner.New()
	s.Spinner = spinner.MiniDot
	s.Style = cursorStyle
	return model{cwd: cwd, spin: s, marked: map[string]bool{}}
}

func (m model) Init() tea.Cmd { return m.spin.Tick }

func (m *model) reloadCmd() tea.Cmd {
	m.busy = "refreshing"
	cwd := m.cwd
	return func() tea.Msg {
		items, err := list(cwd)
		return reloadDoneMsg{items: items, err: err}
	}
}

func (m *model) reload() {
	items, err := list(m.cwd)
	if err != nil {
		m.status, m.statusErr = err.Error(), true
		return
	}
	m.items = items
}

func (m *model) run(busy, ok, switchTo string, args ...string) tea.Cmd {
	m.status = ""
	m.busy = busy
	cwd := m.cwd
	return func() tea.Msg {
		out, err := git(cwd, args...)
		return doneMsg{ok: ok, out: out, err: err, path: switchTo}
	}
}

func (m *model) fail(msg string) tea.Cmd {
	m.status, m.statusErr = msg, true
	return nil
}

// targets returns the items an action applies to: the marked ones, else the cursor row.
func (m *model) targets() []item {
	var ts []item
	for _, it := range m.items {
		if m.marked[it.key()] {
			ts = append(ts, it)
		}
	}
	if len(ts) == 0 && len(m.items) > 0 {
		ts = append(ts, m.items[m.cursor])
	}
	return ts
}

func removeArgs(it item, force bool) []string {
	if it.isBranch {
		flag := "-d"
		if force {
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

func (m *model) removeMany(ts []item, force bool) tea.Cmd {
	var todo, skipped []item
	for _, it := range ts {
		if it.main || it.current || (!force && !it.safe()) {
			skipped = append(skipped, it)
			continue
		}
		todo = append(todo, it)
	}
	if len(todo) == 0 {
		return m.fail(fmt.Sprintf("nothing deletable in %d marked (all main/current or unsafe; f to force)", len(ts)))
	}
	m.status = ""
	m.busy = fmt.Sprintf("deleting %d items", len(todo))
	cwd := m.cwd
	return func() tea.Msg {
		var ok int
		var errs []string
		for _, it := range todo {
			if out, err := git(cwd, removeArgs(it, force)...); err != nil {
				errs = append(errs, it.label()+": "+out)
			} else {
				ok++
			}
		}
		msg := doneMsg{ok: fmt.Sprintf("deleted %d", ok)}
		if len(skipped) > 0 {
			msg.ok += fmt.Sprintf(", skipped %d unsafe", len(skipped))
		}
		if len(errs) > 0 {
			msg.err = fmt.Errorf("partial")
			msg.out = fmt.Sprintf("deleted %d, %d failed: %s", ok, len(errs), strings.Join(errs, "; "))
		}
		msg.reload = true
		return msg
	}
}

func (m *model) remove(force bool) tea.Cmd {
	if len(m.marked) > 0 {
		return m.removeMany(m.targets(), force)
	}
	it := m.items[m.cursor]
	if it.main || it.current {
		return m.fail("cannot remove the " + strings.Join(it.reasons(), ", ") + " worktree")
	}
	if !force && !it.safe() {
		return m.fail("not safe: " + strings.Join(it.reasons(), ", ") + " (press f to force)")
	}
	if it.isBranch {
		return m.run("deleting branch "+it.branch, "deleted branch "+it.branch, "", removeArgs(it, force)...)
	}
	return m.run("removing "+it.path, "removed "+it.path, "", removeArgs(it, force)...)
}

func (m *model) switchTo() tea.Cmd {
	it := m.items[m.cursor]
	if !it.isBranch {
		m.selected = it.path
		return tea.Quit
	}
	path := worktreePathFor(m.items[0].path, it.branch)
	return m.run("creating worktree "+path, "", path, "worktree", "add", path, it.branch)
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case tea.WindowSizeMsg:
		m.height = msg.Height
		return m, nil
	case doneMsg:
		if msg.err != nil {
			m.busy = ""
			m.status, m.statusErr = msg.out, true
			if msg.reload {
				return m, m.reloadCmd()
			}
			return m, nil
		}
		if msg.path != "" {
			m.selected = msg.path
			return m, tea.Quit
		}
		m.status, m.statusErr = msg.ok, false
		return m, m.reloadCmd()
	case reloadDoneMsg:
		m.busy = ""
		if msg.err != nil {
			m.status, m.statusErr = msg.err.Error(), true
			return m, nil
		}
		m.items = msg.items
		live := map[string]bool{}
		for _, it := range m.items {
			live[it.key()] = true
		}
		for k := range m.marked {
			if !live[k] {
				delete(m.marked, k)
			}
		}
		if m.cursor >= len(m.items) {
			m.cursor = max(0, len(m.items)-1)
		}
		return m, nil
	}

	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	if key.String() == "ctrl+c" {
		return m, tea.Quit
	}
	if m.busy != "" {
		return m, nil // ignore input while git is working
	}

	if m.confirm {
		m.confirm = false
		if key.String() == "y" || key.String() == "Y" {
			return m, m.remove(true)
		}
		m.status, m.statusErr = "cancelled", false
		return m, nil
	}

	switch key.String() {
	case "q", "esc":
		return m, tea.Quit
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if m.cursor < len(m.items)-1 {
			m.cursor++
		}
	case "enter", "s":
		if len(m.items) > 0 {
			return m, m.switchTo()
		}
	case "d":
		if len(m.items) > 0 {
			return m, m.remove(false)
		}
	case "f":
		if len(m.items) > 0 {
			it := m.items[m.cursor]
			if len(m.marked) == 0 && (it.main || it.current) {
				return m, m.remove(true) // emits the error message
			}
			m.confirm = true
			m.status, m.statusErr = "", false
		}
	case " ":
		if len(m.items) > 0 {
			it := m.items[m.cursor]
			if it.main || it.current {
				return m, m.fail("cannot mark the " + strings.Join(it.reasons(), ", ") + " worktree")
			}
			k := it.key()
			if m.marked[k] {
				delete(m.marked, k)
			} else {
				m.marked[k] = true
			}
			m.status = ""
			if m.cursor < len(m.items)-1 {
				m.cursor++
			}
		}
	case "a":
		// toggle: mark every safe item, or clear all marks if any are set
		if len(m.marked) > 0 {
			m.marked = map[string]bool{}
		} else {
			for _, it := range m.items {
				if it.safe() {
					m.marked[it.key()] = true
				}
			}
		}
		m.status = ""
	case "r":
		m.status = ""
		return m, m.reloadCmd()
	}
	m.scroll(m.rows()) // persist offset so the window follows the cursor
	return m, nil
}

type row struct {
	text string
	idx  int // item index, or -1 for a header line
}

func (m model) rows() []row {
	rows := []row{{text: titleStyle.Render("worktrees"), idx: -1}}
	for i, it := range m.items {
		if it.isBranch && (i == 0 || !m.items[i-1].isBranch) {
			rows = append(rows, row{text: "", idx: -1}, row{text: titleStyle.Render("branches") + dimStyle.Render("  (no worktree yet; switch creates one)"), idx: -1})
		}
		cursor := "  "
		if i == m.cursor {
			cursor = cursorStyle.Render("> ")
		}
		check := "  "
		if m.marked[it.key()] {
			check = cursorStyle.Render("✔ ")
		}
		mark := okStyle.Render("●")
		if !it.safe() {
			mark = warnStyle.Render("●")
		}
		if it.main || it.current {
			mark = dimStyle.Render("●")
		}
		line := cursor + check + mark + " " + branchStyle.Render(it.label())
		if it.path != "" {
			line += strings.Repeat(" ", max(1, 31-len(it.label()))) + dimStyle.Render(it.path)
		}
		if r := it.reasons(); len(r) > 0 {
			line += "  " + dimStyle.Render("["+strings.Join(r, ", ")+"]")
		}
		rows = append(rows, row{text: line, idx: i})
	}
	return rows
}

// footer lines: blank + status + help
const footerLines = 3

func (m *model) scroll(rows []row) (int, int) {
	visible := len(rows)
	if m.height > 0 {
		visible = max(3, m.height-footerLines-2) // 2: possible "more" indicators
	}
	cur := 0
	for i, r := range rows {
		if r.idx == m.cursor {
			cur = i
		}
	}
	if cur < m.offset {
		m.offset = cur
	}
	if cur >= m.offset+visible {
		m.offset = cur - visible + 1
	}
	m.offset = max(0, min(m.offset, max(0, len(rows)-visible)))
	return m.offset, min(len(rows), m.offset+visible)
}

func (m model) View() string {
	rows := m.rows()
	start, end := m.scroll(rows)

	var b strings.Builder
	if start > 0 {
		b.WriteString(dimStyle.Render(fmt.Sprintf("  ↑ %d more", start)) + "\n")
	}
	for _, r := range rows[start:end] {
		b.WriteString(r.text + "\n")
	}
	if end < len(rows) {
		b.WriteString(dimStyle.Render(fmt.Sprintf("  ↓ %d more", len(rows)-end)) + "\n")
	}

	b.WriteString("\n")
	switch {
	case m.busy != "":
		b.WriteString(m.spin.View() + " " + warnStyle.Render(m.busy+"…") + "\n")
	case m.confirm:
		what := ""
		if n := len(m.marked); n > 0 {
			what = fmt.Sprintf("%d marked items", n)
		} else if it := m.items[m.cursor]; it.isBranch {
			what = "branch " + it.branch
		} else {
			what = it.path
		}
		b.WriteString(warnStyle.Render("force delete "+what+"? (y/N) ") + "\n")
	case m.status != "":
		if m.statusErr {
			b.WriteString(errStyle.Render(m.status) + "\n")
		} else {
			b.WriteString(okStyle.Render(m.status) + "\n")
		}
	case len(m.marked) > 0:
		b.WriteString(cursorStyle.Render(fmt.Sprintf("%d marked", len(m.marked))) + dimStyle.Render("  d/f applies to all marked") + "\n")
	default:
		b.WriteString(okStyle.Render("●") + dimStyle.Render(" safe to delete  ") + warnStyle.Render("●") + dimStyle.Render(" unsafe  ") + dimStyle.Render("● main/current") + "\n")
	}
	b.WriteString(dimStyle.Render("s/enter switch  space mark  a mark all safe  d delete  f force delete  r reload  q quit") + "\n")
	return b.String()
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// --- entry ---

const shellInit = `# swt: add to your ~/.zshrc or ~/.bashrc
#   eval "$(swt --init)"
swt() {
  local dest
  dest="$(command swt "$@")" || return $?
  [ -n "$dest" ] && cd "$dest"
}
`

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--init", "init":
			fmt.Print(shellInit)
			return
		case "-h", "--help":
			fmt.Println("swt: pick a git worktree or branch to switch to, or delete one.\n\nUsage: swt            open the picker\n       swt --init     print shell wrapper (eval it so `swt` can cd)\n\nEnv:   SWT_WORKTREE_DIR  where new worktrees are created (default: next to the main worktree)")
			return
		}
	}

	cwd, _ := os.Getwd()
	if _, err := git(cwd, "rev-parse", "--git-dir"); err != nil {
		fmt.Fprintln(os.Stderr, "swt: not a git repository")
		os.Exit(1)
	}

	m := newModel(cwd)
	m.reload()
	if m.statusErr {
		fmt.Fprintln(os.Stderr, "swt:", m.status)
		os.Exit(1)
	}

	// TUI on stderr so stdout carries only the chosen path for the shell wrapper.
	p := tea.NewProgram(m, tea.WithOutput(os.Stderr))
	final, err := p.Run()
	if err != nil {
		fmt.Fprintln(os.Stderr, "swt:", err)
		os.Exit(1)
	}
	if sel := final.(model).selected; sel != "" {
		fmt.Println(sel)
	}
}
