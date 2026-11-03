package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var (
	// Styles render to stderr: stdout is a pipe under the shell wrapper, which
	// would make lipgloss drop to the no-colour profile.
	render = lipgloss.NewRenderer(os.Stderr)

	titleStyle  = render.NewStyle().Bold(true)
	cursorStyle = render.NewStyle().Foreground(lipgloss.Color("212"))
	branchStyle = render.NewStyle().Foreground(lipgloss.Color("39"))
	dimStyle    = render.NewStyle().Foreground(lipgloss.Color("240"))
	okStyle     = render.NewStyle().Foreground(lipgloss.Color("42"))
	warnStyle   = render.NewStyle().Foreground(lipgloss.Color("214"))
	errStyle    = render.NewStyle().Foreground(lipgloss.Color("196"))
)

type model struct {
	cwd       string
	items     []item
	cursor    int
	height    int             // terminal rows; 0 until the first WindowSizeMsg
	offset    int             // first visible row
	marked    map[string]bool // bulk selection, keyed by item.key()
	confirm   bool            // awaiting y/N for force delete
	busy      string          // non-empty while a git command runs; shown with the spinner
	spin      spinner.Model
	status    string
	statusErr bool
	selected  string // path to switch to; printed on exit
}

// doneMsg is the result of a git command run in the background.
type doneMsg struct {
	status string // shown in the footer
	failed bool   // status is an error message
	path   string // on success, switch to this path and quit
	reload bool   // reload the list even on failure (partial bulk delete)
}

type reloadDoneMsg struct {
	items []item
	err   error
}

func newModel(cwd string, items []item) model {
	s := spinner.New()
	s.Spinner = spinner.MiniDot
	s.Style = cursorStyle
	return model{cwd: cwd, items: items, spin: s, marked: map[string]bool{}}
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

// run executes one git command in the background. On success the footer shows
// ok, or if switchTo is set the picker quits with that path selected.
func (m *model) run(busy, ok, switchTo string, args ...string) tea.Cmd {
	m.status = ""
	m.busy = busy
	cwd := m.cwd
	return func() tea.Msg {
		out, err := git(cwd, args...)
		if err != nil {
			return doneMsg{status: out, failed: true}
		}
		return doneMsg{status: ok, path: switchTo}
	}
}

func (m *model) fail(msg string) tea.Cmd {
	m.status, m.statusErr = msg, true
	return nil
}

func (m *model) remove(force bool) tea.Cmd {
	if len(m.marked) > 0 {
		return m.removeMarked(force)
	}
	it := m.items[m.cursor]
	if why := it.protectedReason(); why != "" {
		return m.fail("cannot remove the " + why + " worktree")
	}
	if !force && !it.safe() {
		return m.fail("not safe: " + strings.Join(it.reasons(), ", ") + " (press f to force)")
	}
	if it.isBranch {
		return m.run("deleting branch "+it.branch, "deleted branch "+it.branch, "", removeArgs(it, force)...)
	}
	return m.run("removing "+it.path, "removed "+it.path, "", removeArgs(it, force)...)
}

// removeMarked deletes every marked item. Without force, unsafe ones are skipped.
func (m *model) removeMarked(force bool) tea.Cmd {
	var todo []item
	skipped := 0
	for _, it := range m.items {
		switch {
		case !m.marked[it.key()]:
		case !force && !it.safe():
			skipped++
		default:
			todo = append(todo, it)
		}
	}
	if len(todo) == 0 {
		return m.fail(fmt.Sprintf("nothing deletable in %d marked (all unsafe; f to force)", skipped))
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
		msg := doneMsg{status: fmt.Sprintf("deleted %d", ok), reload: true}
		if skipped > 0 {
			msg.status += fmt.Sprintf(", skipped %d unsafe", skipped)
		}
		if len(errs) > 0 {
			msg.status += fmt.Sprintf(", %d failed: %s", len(errs), strings.Join(errs, "; "))
			msg.failed = true
		}
		return msg
	}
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
		m.busy = ""
		m.status, m.statusErr = msg.status, msg.failed
		switch {
		case !msg.failed && msg.path != "":
			m.selected = msg.path
			return m, tea.Quit
		case !msg.failed || msg.reload:
			return m, m.reloadCmd()
		}
		return m, nil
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
		m.cursor = min(m.cursor, max(0, len(m.items)-1))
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
	case "r":
		m.status = ""
		return m, m.reloadCmd()
	case "up", "k":
		m.cursor = max(0, m.cursor-1)
	case "down", "j":
		m.cursor = min(len(m.items)-1, m.cursor+1)
	}
	if len(m.items) == 0 {
		return m, nil
	}

	it := m.items[m.cursor]
	switch key.String() {
	case "enter", "s":
		return m, m.switchTo()
	case "d":
		return m, m.remove(false)
	case "f":
		if why := it.protectedReason(); len(m.marked) == 0 && why != "" {
			return m, m.fail("cannot remove the " + why + " worktree")
		}
		m.confirm = true
		m.status, m.statusErr = "", false
	case " ":
		if why := it.protectedReason(); why != "" {
			return m, m.fail("cannot mark the " + why + " worktree")
		}
		if k := it.key(); m.marked[k] {
			delete(m.marked, k)
		} else {
			m.marked[k] = true
		}
		m.status = ""
		m.cursor = min(len(m.items)-1, m.cursor+1)
	case "a":
		// Mark every safe item, or clear all marks if any are set.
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
	}
	m.offset, _ = m.window(m.rows()) // keep the viewport following the cursor
	return m, nil
}

type row struct {
	text string
	idx  int // item index, or -1 for a header line
}

func (m model) rows() []row {
	width := 0
	for _, it := range m.items {
		if it.path != "" {
			width = max(width, lipgloss.Width(it.label()))
		}
	}

	rows := []row{{text: titleStyle.Render("worktrees"), idx: -1}}
	for i, it := range m.items {
		if it.isBranch && (i == 0 || !m.items[i-1].isBranch) {
			rows = append(rows,
				row{text: "", idx: -1},
				row{text: titleStyle.Render("branches") + dimStyle.Render("  (no worktree yet; switch creates one)"), idx: -1},
			)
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
		switch {
		case it.protectedReason() != "":
			mark = dimStyle.Render("●")
		case !it.safe():
			mark = warnStyle.Render("●")
		}
		label := branchStyle.Render(it.label())
		if it.path != "" {
			label = branchStyle.Render(fmt.Sprintf("%-*s", width, it.label())) + "  " + dimStyle.Render(it.path)
		}
		line := cursor + check + mark + " " + label
		if r := it.reasons(); len(r) > 0 {
			line += "  " + dimStyle.Render("["+strings.Join(r, ", ")+"]")
		}
		rows = append(rows, row{text: line, idx: i})
	}
	return rows
}

// footerLines is the blank line, status line and help line under the list.
const footerLines = 3

// window returns the half-open range of rows to draw. It starts from m.offset
// and moves only as far as needed to keep the cursor's row in view.
func (m model) window(rows []row) (start, end int) {
	visible := len(rows)
	if m.height > 0 {
		visible = max(3, m.height-footerLines-2) // 2: room for the "more" indicators
	}
	cur := 0
	for i, r := range rows {
		if r.idx == m.cursor {
			cur = i
		}
	}
	start = m.offset
	if cur < start {
		start = cur
	}
	if cur >= start+visible {
		start = cur - visible + 1
	}
	start = max(0, min(start, len(rows)-visible))
	return start, min(len(rows), start+visible)
}

func (m model) View() string {
	rows := m.rows()
	start, end := m.window(rows)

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

	b.WriteString("\n" + m.statusLine() + "\n")
	b.WriteString(dimStyle.Render("s/enter switch  space mark  a mark all safe  d delete  f force delete  r reload  q quit") + "\n")
	return b.String()
}

func (m model) statusLine() string {
	switch {
	case m.busy != "":
		return m.spin.View() + " " + warnStyle.Render(m.busy+"…")
	case m.confirm:
		var what string
		if n := len(m.marked); n > 0 {
			what = fmt.Sprintf("%d marked items", n)
		} else if it := m.items[m.cursor]; it.isBranch {
			what = "branch " + it.branch
		} else {
			what = it.path
		}
		return warnStyle.Render("force delete " + what + "? (y/N) ")
	case m.statusErr:
		return errStyle.Render(m.status)
	case m.status != "":
		return okStyle.Render(m.status)
	case len(m.marked) > 0:
		return cursorStyle.Render(fmt.Sprintf("%d marked", len(m.marked))) + dimStyle.Render("  d/f applies to all marked")
	}
	return okStyle.Render("●") + dimStyle.Render(" safe to delete  ") + warnStyle.Render("●") + dimStyle.Render(" unsafe  ") + dimStyle.Render("● main/current")
}
