package tui

import (
	"errors"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// The connect screen renders the module's own ConnectStep (what it found on
// this machine, as data): tick candidates with space, enter, a yes for each
// one that runs a program, then a name for each. The module checks each pick
// before anything is written.
const scrSetConnect screen = "settings-connect"

type connectState struct {
	mod     string
	step    *module.ConnectStep
	loading bool
	err     string
	cursor  int // 0..len(Candidates): the last row is the manual form
	ticked  map[int]bool
}

func connState(m *Model) *connectState {
	return stateOf(m, scrSetConnect, func() *connectState { return &connectState{ticked: map[int]bool{}} })
}

type connectStepMsg struct {
	mod  string
	step *module.ConnectStep
	err  error
}

// startConnect opens the connect screen for a module and asks it what it found.
func (m *Model) startConnect(mod string) tea.Cmd {
	s := connState(m)
	s.mod, s.step, s.err, s.loading, s.cursor, s.ticked = mod, nil, "", true, 0, map[int]bool{}
	a := m.app
	return tea.Batch(m.open(scrSetConnect), func() tea.Msg {
		st, err := a.ConnectStep(mod)
		return connectStepMsg{mod, st, err}
	}, m.spin.Tick)
}

type settingsConnect struct{}

func (settingsConnect) ID() screen { return scrSetConnect }
func (settingsConnect) Title(m *Model) string {
	return "settings › modules › " + app.ModuleLabel(connState(m).mod) + " › connect"
}
func (settingsConnect) Init(*Model) tea.Cmd { return nil }
func (settingsConnect) Keys() []OpenKey     { return nil }
func (settingsConnect) Help() []HelpRow {
	return []HelpRow{{"Connect", "space", "tick or untick a candidate"}, {"Connect", "enter", "next: consent where needed, then names, then the check"}}
}

func (settingsConnect) Msg(m *Model, msg tea.Msg) (tea.Cmd, bool) {
	s := connState(m)
	if r, ok := msg.(connectStepMsg); ok {
		if r.mod != s.mod {
			return nil, true
		}
		s.loading, s.step = false, r.step
		if r.err != nil {
			s.err = r.err.Error()
		}
		return nil, true
	}
	return nil, false
}

func (settingsConnect) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := connState(m)
	if s.step == nil {
		if k.String() == "esc" {
			return m, m.openModulePage(s.mod)
		}
		return m, nil
	}
	n := len(s.step.Candidates)
	rows := n
	if s.step.ManualLabel != "" {
		rows++
	}
	switch k.String() {
	case "esc":
		return m, m.openModulePage(s.mod)
	case "up", "k":
		if s.cursor > 0 {
			s.cursor--
		}
	case "down", "j":
		if s.cursor < rows-1 {
			s.cursor++
		}
	case " ", "x":
		if s.cursor < n && !s.step.Candidates[s.cursor].Connected {
			s.ticked[s.cursor] = !s.ticked[s.cursor]
		}
	case "enter":
		if s.cursor >= n && s.step.ManualLabel != "" {
			return m, m.manualForm(s)
		}
		var picks []int
		for i := range s.step.Candidates {
			if s.ticked[i] {
				picks = append(picks, i)
			}
		}
		if len(picks) == 0 {
			m.setFlash(false, "tick at least one with space")
			return m, nil
		}
		return m, m.consentThenNames(s, picks, 0, nil)
	}
	return m, nil
}

// consentThenNames asks a yes for each picked candidate that runs a program,
// then opens the names form.
func (m *Model) consentThenNames(s *connectState, picks []int, i int, consent []string) tea.Cmd {
	for ; i < len(picks); i++ {
		c := s.step.Candidates[picks[i]]
		if !c.Consent {
			continue
		}
		next := i + 1
		id := c.ID
		body := []string{"Checking " + app.Printable(id) + " runs a program or a login on this machine."}
		if c.Hint != "" {
			body = []string{"Checking " + app.Printable(id) + " runs: " + app.Printable(c.Hint)}
		}
		if c.Warning != "" {
			body = append(body, app.Printable(c.Warning))
		}
		m.modal = &modal{
			title: "Allow it to run?",
			body:  body,
			opts: []option{
				{"y", "yes, run it to check", func() tea.Cmd {
					return m.consentThenNames(s, picks, next, append(append([]string(nil), consent...), id))
				}},
				{"n", "no, skip", func() tea.Cmd {
					return m.skipConsent(s, picks, picks[i])
				}},
			},
			cursor: 1,
		}
		return nil
	}
	return m.namesForm(s, picks, consent)
}

// skipConsent unticks the candidate the user declined and goes on with the
// other ticks; with none left it stays on step 1 with a hint.
func (m *Model) skipConsent(s *connectState, picks []int, skipped int) tea.Cmd {
	s.ticked[skipped] = false
	var rest []int
	for _, p := range picks {
		if p != skipped {
			rest = append(rest, p)
		}
	}
	if len(rest) == 0 {
		m.setFlash(false, "skipped %s: tick another with space", app.Printable(s.step.Candidates[skipped].ID))
		return nil
	}
	return m.consentThenNames(s, rest, 0, nil)
}

func (m *Model) namesForm(s *connectState, picks []int, consent []string) tea.Cmd {
	mod := s.mod
	f := newForm("Name the connections")
	f.intro = []string{"Step 2 of 2. Each one is checked first; nothing is saved if a check fails.", "A connection name is stable: roles refer to it."}
	for _, i := range picks {
		c := s.step.Candidates[i]
		def := c.Name
		if def == "" {
			def = c.ID
		}
		fl := f.add(app.Printable(c.ID), def, strings.Join(c.Columns[1:], " · "), true)
		fl.in.SetValue(def)
	}
	f.enterSubmits = true
	f.submit = func() tea.Cmd {
		p := map[string]string{}
		for j, i := range picks {
			p[s.step.Candidates[i].ID] = f.value(j)
		}
		return m.runConnect(f, mod, p, nil, consent)
	}
	m.form = f
	return nil
}

func (m *Model) manualForm(s *connectState) tea.Cmd {
	mod := s.mod
	f := newForm(strings.TrimPrefix(s.step.ManualLabel, "+ "))
	for _, fd := range s.step.Manual {
		hint := fd.Description
		if fd.Example != "" {
			hint += " e.g. " + fd.Example
		}
		f.add(fd.Name, fd.Example, hint, fd.Required)
	}
	f.submit = func() tea.Cmd {
		man := map[string]any{}
		for i, fd := range s.step.Manual {
			if v := f.value(i); v != "" {
				man[fd.Name] = v
			}
		}
		return m.runConnect(f, mod, nil, man, nil)
	}
	m.form = f
	return nil
}

func (m *Model) runConnect(f *form, mod string, picks map[string]string, manual map[string]any, consent []string) tea.Cmd {
	a := m.app
	var res *app.ConnectResult
	return m.saveCmd(f, "checking with "+app.ModuleLabel(mod)+"…", "Connected", func() error {
		var err error
		res, err = a.Connect(mod, picks, manual, consent)
		var fe *module.FriendlyError
		if errors.As(err, &fe) {
			a.LogDetail("connect " + mod + ": " + fe.Detail())
		}
		return err
	}, func(m *Model) tea.Cmd {
		if res != nil {
			m.setFlash(true, "✓ %s", app.Printable(strings.Join(res.Checked, "; ")))
		}
		return m.openModulePage(mod)
	})
}

func (settingsConnect) View(m *Model) (string, string) {
	s := connState(m)
	label := app.ModuleLabel(s.mod)
	var b strings.Builder
	if s.step == nil {
		b.WriteString(titleStyle.Render("Connect to "+label) + "\n\n")
		if s.err != "" {
			b.WriteString(errStyle.Render(app.Printable(s.err)) + "\n")
		} else {
			b.WriteString(m.spin.View() + " " + dimStyle.Render("looking on this machine…") + "\n")
		}
		return b.String(), hints("esc", "back")
	}
	st := s.step
	b.WriteString(titleStyle.Render(app.Printable(st.Title)) + "\n")
	b.WriteString(dimStyle.Render(label+" module · step 1 of 2") + faintStyle.Render(" · "+app.Printable(st.Hint)) + "\n\n")
	var rows [][]string
	for i, c := range st.Candidates {
		box := "[ ]"
		switch {
		case c.Connected:
			box = "[x]"
		case s.ticked[i]:
			box = "[x]"
		}
		row := []string{box}
		for _, col := range c.Columns {
			row = append(row, app.Printable(col))
		}
		for len(row) < len(st.Headers)+1 {
			row = append(row, "")
		}
		note := ""
		switch {
		case c.Connected:
			note = "connected"
		case c.Warning != "":
			note = "! " + app.Printable(c.Warning)
		}
		rows = append(rows, append(row, note))
	}
	head := append([]string{""}, st.Headers...)
	head = append(head, "")
	off := 0
	sel := s.cursor
	if sel >= len(st.Candidates) {
		sel = -1
	}
	if len(rows) == 0 {
		b.WriteString(dimStyle.Render("Nothing found on this machine.") + "\n")
	} else {
		b.WriteString(m.table(tableSpec{
			id: "settings-connect", head: head, rows: rows, max: append(append([]int{3}, 28, 22, 30, 30), 60), sel: sel, offset: &off, visible: max(1, m.bodyHeight()-10),
			cell: func(r, c int, txt string, base lipgloss.Style) string {
				cand := st.Candidates[r]
				switch {
				case c == 0 && strings.HasPrefix(txt, "[x]"):
					return base.Foreground(accent).Render(txt)
				case c == len(head)-1 && cand.Connected:
					return base.Foreground(faint).Render(txt)
				case c == len(head)-1:
					return base.Foreground(warnCol).Render(txt)
				case cand.Consent && c == len(head)-2:
					return base.Foreground(warnCol).Render(txt)
				case c == 1 || c == 0:
					return base.Render(txt)
				}
				return base.Foreground(muted).Render(txt)
			},
		}))
	}
	if st.Note != "" {
		b.WriteString("\n")
		for _, l := range aiWrap(app.Printable(st.Note), max(20, m.width-2*gutter)) {
			b.WriteString(dimStyle.Render(l) + "\n")
		}
	}
	if st.ManualLabel != "" {
		line := "Or: " + app.Printable(st.ManualLabel)
		if s.cursor == len(st.Candidates) {
			b.WriteString("\n" + lipgloss.NewStyle().Foreground(accent).Bold(true).Render("▌"+line) + "\n")
		} else {
			b.WriteString("\n" + dimStyle.Render("Or: ") + keyStyle.Render(app.Printable(st.ManualLabel)) + "\n")
		}
	}
	return b.String(), hints("space", "tick", "enter", "next: check and name", "esc", "cancel")
}

func init() { register(settingsConnect{}) }
