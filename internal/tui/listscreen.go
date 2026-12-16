package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// A listScreen is a table with row actions, loaded in the background. The
// parity screens (team, secrets, sync, orphans, plugins, doctor) are all
// built from it; each one lives in its own file and registers itself.

// listResult is what a load returns: the header and rows to show, the
// matching data values (handed to the actions), and lines shown above.
type listResult struct {
	head []string
	rows [][]string
	data []any
	info []string
}

// listAction is a key on a list screen. run gets the data of the selected
// row (nil for actions that don't need one, which set global).
type listAction struct {
	key, label string
	global     bool
	run        func(m *Model, d any) tea.Cmd
}

type listState struct {
	res     listResult
	cursor  int
	offset  int
	loading bool
	err     string
}

type (
	listLoaded struct {
		id  screen
		res listResult
		err error
	}
	// listOpMsg ends an action started with listOp.
	listOpMsg struct {
		id   screen
		text string
		err  error
	}
)

type listScreen struct {
	id      screen
	title   string
	empty   string
	opens   []OpenKey
	help    []HelpRow
	load    func(m *Model) (listResult, error)
	actions []listAction
	// empty is the bold line of the empty state, emptySub the muted sentence
	// under it, emptyKey and emptyLabel the keycap action (optional).
	emptySub, emptyKey, emptyLabel string
	// tone colours one cell of a row (a status word): the column, the colour.
	tone func(row []string) (col int, c lipgloss.AdaptiveColor, ok bool)
	// detail returns lines shown under the table for the selected row.
	detail func(d any) []string
	// msg handles the screen's own messages (optional).
	msg func(m *Model, msg tea.Msg) (tea.Cmd, bool)
}

func (s *listScreen) st(m *Model) *listState {
	return stateOf(m, s.id, func() *listState { return &listState{} })
}

func (s *listScreen) ID() screen          { return s.id }
func (s *listScreen) Title(*Model) string { return s.title }
func (s *listScreen) Keys() []OpenKey     { return s.opens }
func (s *listScreen) Help() []HelpRow     { return s.help }

func (s *listScreen) Init(m *Model) tea.Cmd {
	ls := s.st(m)
	ls.cursor, ls.offset, ls.err = 0, 0, ""
	return s.reload(m)
}

func (s *listScreen) reload(m *Model) tea.Cmd {
	s.st(m).loading = true
	id, load := s.id, s.load
	return tea.Batch(func() tea.Msg {
		res, err := load(m)
		return listLoaded{id, res, err}
	}, m.spin.Tick)
}

func (s *listScreen) Msg(m *Model, msg tea.Msg) (tea.Cmd, bool) {
	if s.msg != nil {
		if cmd, ok := s.msg(m, msg); ok {
			return cmd, true
		}
	}
	switch msg := msg.(type) {
	case listLoaded:
		if msg.id != s.id {
			return nil, false
		}
		ls := s.st(m)
		ls.loading = false
		ls.err = ""
		if msg.err != nil {
			ls.err = msg.err.Error()
		} else {
			ls.res = msg.res
		}
		if ls.cursor >= len(ls.res.rows) {
			ls.cursor = max(0, len(ls.res.rows)-1)
		}
		return nil, true
	case formDoneMsg:
		if msg.id != s.id {
			return nil, false
		}
		return m.onFormDone(msg), true
	case listOpMsg:
		if msg.id != s.id {
			return nil, false
		}
		m.busy = ""
		if msg.err != nil {
			m.setFlash(false, "%v", msg.err)
		} else {
			m.setFlash(true, "%s", msg.text)
		}
		return tea.Batch(s.reload(m), loadCmd(m.app)), true
	}
	return nil, false
}

func (s *listScreen) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	ls := s.st(m)
	n := len(ls.res.rows)
	switch k.String() {
	case "esc":
		m.screen = scrAgents
		return m, nil
	case "up", "k":
		if ls.cursor > 0 {
			ls.cursor--
		}
		return m, nil
	case "down", "j":
		if ls.cursor < n-1 {
			ls.cursor++
		}
		return m, nil
	case "r":
		return m, s.reload(m)
	}
	if m.busy != "" {
		return m, nil
	}
	for _, a := range s.actions {
		if a.key != k.String() {
			continue
		}
		if a.global {
			return m, a.run(m, nil)
		}
		if ls.cursor < n && ls.cursor < len(ls.res.data) {
			return m, a.run(m, ls.res.data[ls.cursor])
		}
		return m, nil
	}
	return m, nil
}

// mark is the glyph of a level in a status cell: ok, warn or bad.
func mark(level string) string {
	switch level {
	case "ok":
		return "●"
	case "warn":
		return "◐"
	case "fail", "bad":
		return "✕"
	}
	return "○"
}

// normalCase turns "AGENT" into "Agent".
func normalCase(s string) string { return capitalize(strings.ToLower(s)) }

func (s *listScreen) Summary(m *Model) string {
	ls := s.st(m)
	if len(ls.res.rows) == 0 {
		return ""
	}
	return plural(len(ls.res.rows), "item", "items")
}

func (s *listScreen) View(m *Model) (string, string) {
	ls := s.st(m)
	pairs := []string{"↑/↓", "move"}
	for _, a := range s.actions {
		pairs = append(pairs, a.key, a.label)
	}
	pairs = append(pairs, "r", "refresh", "esc", "back")
	foot := hints(pairs...)
	var b strings.Builder
	for _, l := range ls.res.info {
		b.WriteString(l + "\n")
	}
	if ls.loading && len(ls.res.rows) == 0 {
		b.WriteString(m.spin.View() + " " + dimStyle.Render("loading…") + "\n")
		return b.String(), foot
	}
	if ls.err != "" {
		b.WriteString(errStyle.Render("✕ error: ") + ls.err + "\n")
	}
	if len(ls.res.rows) == 0 {
		if ls.err == "" {
			return m.emptyState(s.empty, s.emptySub, s.emptyKey, s.emptyLabel), foot
		}
		return b.String(), foot
	}
	var head []string
	for _, h := range ls.res.head {
		head = append(head, normalCase(h))
	}
	visible := max(2, m.bodyHeight()-len(ls.res.info)-1)
	if s.detail != nil {
		visible = max(2, visible-5)
	}
	b.WriteString(m.table(tableSpec{
		id: string(s.id), head: head, rows: ls.res.rows, sel: ls.cursor, offset: &ls.offset, visible: visible,
		cell: func(r, c int, txt string, base lipgloss.Style) string {
			if s.tone != nil {
				if col, tc, ok := s.tone(ls.res.rows[r]); ok && col == c {
					return base.Foreground(tc).Render(txt)
				}
			}
			if c == 0 {
				return base.Render(txt)
			}
			return base.Foreground(muted).Render(txt)
		},
	}))
	if s.detail != nil && ls.cursor < len(ls.res.data) {
		b.WriteString("\n")
		for _, l := range s.detail(ls.res.data[ls.cursor]) {
			b.WriteString(l + "\n")
		}
	}
	return b.String(), foot
}

// listOp runs fn in the background; the screen reloads when it ends.
func (m *Model) listOp(id screen, busy, ok string, fn func() error) tea.Cmd {
	return m.startBusy(busy, func() tea.Msg { return listOpMsg{id, ok, fn()} })
}

// confirmModal asks before a destructive action; cancel is the default.
func (m *Model) confirmModal(title string, body []string, yes string, run func() tea.Cmd) {
	m.modal = &modal{
		title:  title,
		body:   body,
		opts:   []option{{"y", yes, run}, {"n", "cancel", nil}},
		cursor: 1,
		danger: true,
	}
}

// pickModal shows a list of choices; run gets the chosen one.
func (m *Model) pickModal(title string, body []string, choices []string, run func(choice string) tea.Cmd) {
	md := &modal{title: title, body: body, list: true}
	for _, c := range choices {
		c := c
		md.opts = append(md.opts, option{"", c, func() tea.Cmd { return run(c) }})
	}
	if len(choices) == 0 {
		md.body = append(md.body, dimStyle.Render("Nothing to choose from."))
		md.opts = []option{{"c", "close", nil}}
	}
	m.modal = md
}

// registerList registers a list screen and an action that opens it.
func registerList(s *listScreen, actionName, group string) {
	register(s)
	key := ""
	if len(s.opens) > 0 {
		key = s.opens[0].Key
	}
	id := s.id
	registerAction(Action{Name: actionName, Group: group, Key: key, Run: func(m *Model) tea.Cmd { return m.open(id) }})
}

// formDoneMsg ends a form submit that belongs to a list screen: on success the
// form closes and the screen reloads; on error the form stays open with the
// message, values kept.
type formDoneMsg struct {
	f    *form
	id   screen
	text string
	err  error
}

func (m *Model) onFormDone(msg formDoneMsg) tea.Cmd {
	m.busy = ""
	if msg.err != nil {
		if m.form == msg.f {
			msg.f.busy = false
			msg.f.err = msg.err.Error()
		} else {
			m.setFlash(false, "%v", msg.err)
		}
		return nil
	}
	if m.form == msg.f {
		m.form = nil
	}
	m.setFlash(true, "%s", msg.text)
	cmds := []tea.Cmd{loadCmd(m.app)}
	if s, ok := screens[msg.id].(*listScreen); ok && m.screen == msg.id {
		cmds = append(cmds, s.reload(m))
	}
	return tea.Batch(cmds...)
}
