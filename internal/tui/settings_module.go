package tui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// The module page (Settings › Modules › AWS): the module's connections above
// its module-wide settings. What a connection is, and how one is added, is
// the module's own (see internal/module/connect.go); this screen only lists
// them, marks this machine's default, and starts the module's connect step
// (settings_connect.go).
const scrSetModule screen = "settings-module"

type connCheck struct {
	ok  bool
	at  time.Time
	msg string
}

type modPageState struct {
	mod      string
	conns    []app.ConnectionInfo
	field    string
	settings []app.ModuleSetting
	cursor   int // 0..len(conns): the last row is "+ Connect…"
	loaded   bool
	err      string
	checks   map[string]connCheck
	pending  map[string]bool
}

type modPageMsg struct {
	mod      string
	conns    []app.ConnectionInfo
	field    string
	settings []app.ModuleSetting
	err      error
}

// connDoneMsg is the result of a disconnect or a connect run in the background.
type connDoneMsg struct {
	mod, text string
	err       error
}

type connCheckMsg struct {
	mod, name string
	lines     []string
	err       error
}

func modPage(m *Model) *modPageState {
	return stateOf(m, scrSetModule, func() *modPageState {
		return &modPageState{checks: map[string]connCheck{}, pending: map[string]bool{}}
	})
}

func modPageCmd(a *app.App, mod string) tea.Cmd {
	return func() tea.Msg {
		r := modPageMsg{mod: mod, field: a.ConnectionField(mod)}
		var err error
		if r.conns, err = a.Connections(mod); err != nil {
			r.err = err
			return r
		}
		r.settings, _ = a.ModuleSettings(mod)
		return r
	}
}

// openModulePage opens the page of a module.
func (m *Model) openModulePage(mod string) tea.Cmd {
	s := modPage(m)
	s.mod, s.cursor, s.loaded, s.err = mod, 0, false, ""
	s.checks, s.pending = map[string]connCheck{}, map[string]bool{}
	return m.open(scrSetModule)
}

type settingsModule struct{}

func (settingsModule) ID() screen { return scrSetModule }
func (settingsModule) Title(m *Model) string {
	return "settings › modules › " + app.ModuleLabel(modPage(m).mod)
}
func (settingsModule) Init(m *Model) tea.Cmd {
	s := modPage(m)
	s.loaded = false
	return modPageCmd(m.app, s.mod)
}
func (settingsModule) Keys() []OpenKey { return nil }
func (settingsModule) Help() []HelpRow {
	return []HelpRow{
		{"Module", "enter", "make the selected connection the default on this machine (or connect, on the last row)"},
		{"Module", "c / d / e / r", "connect, disconnect, edit the module's settings, re-check the connection"},
	}
}

func (settingsModule) Msg(m *Model, msg tea.Msg) (tea.Cmd, bool) {
	s := modPage(m)
	switch msg := msg.(type) {
	case modPageMsg:
		if msg.mod != s.mod {
			return nil, true
		}
		s.loaded, s.conns, s.field, s.settings = true, msg.conns, msg.field, msg.settings
		s.err = ""
		if msg.err != nil {
			s.err = msg.err.Error()
		}
		if s.cursor > len(s.conns) {
			s.cursor = len(s.conns)
		}
		return nil, true
	case connDoneMsg:
		m.busy = ""
		if msg.err != nil {
			m.setFlash(false, "%v", msg.err)
		} else {
			m.setFlash(true, "%s", msg.text)
		}
		return modPageCmd(m.app, msg.mod), true
	case connCheckMsg:
		delete(s.pending, msg.name)
		var ce *module.ConsentError
		switch {
		case errors.As(msg.err, &ce):
			return m.askRecheckConsent(msg.mod, msg.name, ce), true
		case msg.err != nil:
			s.checks[msg.name] = connCheck{ok: false, at: time.Now(), msg: msg.err.Error()}
		default:
			s.checks[msg.name] = connCheck{ok: true, at: time.Now(), msg: strings.Join(msg.lines, "; ")}
		}
		return nil, true
	}
	return nil, false
}

func (m *Model) askRecheckConsent(mod, name string, ce *module.ConsentError) tea.Cmd {
	m.modal = &modal{
		title: "Run a program to check " + name + "?",
		body:  []string{app.Printable(ce.Reason)},
		opts: []option{
			{"y", "yes, check it", func() tea.Cmd { return m.recheck(mod, name, []string{ce.ID}) }},
			{"n", "no", nil},
		},
		cursor: 1,
	}
	return nil
}

func (m *Model) recheck(mod, name string, consent []string) tea.Cmd {
	s := modPage(m)
	s.pending[name] = true
	a := m.app
	return tea.Batch(func() tea.Msg {
		lines, err := a.CheckConnection(mod, name, consent)
		return connCheckMsg{mod: mod, name: name, lines: lines, err: err}
	}, m.spin.Tick)
}

func (settingsModule) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := modPage(m)
	switch k.String() {
	case "esc":
		return m, m.open(scrSetModules)
	case "up", "k":
		if s.cursor > 0 {
			s.cursor--
		}
	case "down", "j":
		if s.cursor < len(s.conns) {
			s.cursor++
		}
	case "c":
		return m, m.startConnect(s.mod)
	case "enter":
		if s.cursor >= len(s.conns) {
			return m, m.startConnect(s.mod)
		}
		c := s.conns[s.cursor]
		if err := m.app.SetDefaultConnection(s.mod, c.Name); err != nil {
			m.setFlash(false, "%v", err)
			return m, nil
		}
		m.setFlash(true, "★ %s is now the default %s on this machine", app.Printable(c.Name), app.ModuleLabel(s.mod))
		return m, modPageCmd(m.app, s.mod)
	case "e":
		return m, m.editModuleSettings(s.mod)
	case "r":
		if s.cursor < len(s.conns) {
			return m, m.recheck(s.mod, s.conns[s.cursor].Name, nil)
		}
	case "d":
		if s.cursor < len(s.conns) {
			return m, m.confirmDisconnect(s.mod, s.conns[s.cursor].Name)
		}
	}
	return m, nil
}

func (m *Model) editModuleSettings(mod string) tea.Cmd {
	for _, mm := range m.app.Modules() {
		if in := mm.Info(); in.Name == mod {
			return m.moduleForm(modRow{name: mod, desc: in.Description, untrusted: app.IsUntrusted(mm)})
		}
	}
	return nil
}

func (m *Model) confirmDisconnect(mod, name string) tea.Cmd {
	if roles, err := m.app.RolesPinning(mod, name); err == nil && len(roles) > 0 {
		m.setFlash(false, "%s is used by role %s: change or delete them first", app.Printable(name), app.Printable(strings.Join(roles, ", ")))
		return nil
	}
	a := m.app
	m.modal = &modal{
		title:  "Disconnect " + app.Printable(name) + "?",
		body:   []string{"Removes it from agentctl.yaml for everyone in this workspace. Nothing is deleted in the cloud."},
		danger: true,
		opts: []option{
			{"d", "disconnect", func() tea.Cmd {
				return m.startBusy("disconnecting "+app.Printable(name)+"…", func() tea.Msg {
					return connDoneMsg{mod: mod, text: "Disconnected " + app.Printable(name), err: a.Disconnect(mod, name)}
				})
			}},
			{"c", "cancel", nil},
		},
		cursor: 1,
	}
	return nil
}

func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	}
	return fmt.Sprintf("%d h ago", int(d.Hours()))
}

func (settingsModule) View(m *Model) (string, string) {
	s := modPage(m)
	var b strings.Builder
	if !s.loaded {
		b.WriteString(m.spin.View() + " " + dimStyle.Render("loading…") + "\n")
		return b.String(), hints("esc", "back")
	}
	noun := strings.ReplaceAll(s.field, "_", " ")
	if noun == "" {
		noun = "connection"
	}
	b.WriteString(titleStyle.Render("Connections") + "  " + dimStyle.Render(noun+"s agentctl can manage · shared in agentctl.yaml") + "\n")
	if s.err != "" {
		b.WriteString(errStyle.Render("could not list them: "+app.Printable(s.err)) + "\n")
	}
	var rows [][]string
	def := ""
	for _, c := range s.conns {
		star := " "
		if c.Default {
			star, def = "★", c.Name
		}
		about := strings.TrimSpace(strings.TrimPrefix(c.Label, c.Name))
		chk := "not checked"
		switch ck, ok := s.checks[c.Name]; {
		case s.pending[c.Name]:
			chk = "checking…"
		case ok && ck.ok:
			chk = "✓ " + ago(ck.at)
		case ok:
			chk = "✗ " + trunc(app.Printable(ck.msg), 48)
		}
		rows = append(rows, []string{star + " " + app.Printable(c.Name), app.Printable(about), app.Printable(c.Detail), chk})
	}
	off := 0
	sel := s.cursor
	if sel >= len(s.conns) {
		sel = -1
	}
	if len(rows) > 0 {
		b.WriteString(m.table(tableSpec{
			id: "settings-module", head: []string{"  Name", capitalize(noun), "Managed with", "Checked"}, rows: rows, max: []int{24, 28, 40, 40},
			sel: sel, offset: &off, visible: max(1, m.bodyHeight()-12),
			cell: func(r, c int, txt string, base lipgloss.Style) string {
				switch c {
				case 0:
					if s.conns[r].Default {
						return base.Foreground(warnCol).Render(txt[:strings.Index(txt, "★")+len("★")]) + base.Render(txt[strings.Index(txt, "★")+len("★"):])
					}
					return base.Render(txt)
				case 3:
					switch {
					case strings.HasPrefix(txt, "✓"):
						return base.Foreground(okColor).Render(txt)
					case strings.HasPrefix(txt, "✗"):
						return base.Foreground(badCol).Render(txt)
					}
					return base.Foreground(faint).Render(txt)
				}
				return base.Foreground(muted).Render(txt)
			},
		}))
	} else {
		b.WriteString(dimStyle.Render("  none yet") + "\n")
	}
	add := "  + Connect " + aOrAn(noun) + " " + noun + "…"
	if s.cursor == len(s.conns) {
		b.WriteString(lipgloss.NewStyle().Foreground(accent).Bold(true).Render("▌"+add[1:]) + "\n")
	} else {
		b.WriteString(keyStyle.Render(add) + "\n")
	}
	b.WriteString("\n")
	if def != "" {
		b.WriteString(lipgloss.NewStyle().Foreground(warnCol).Render("★") + " " + dimStyle.Render("default on this machine: ") + titleStyle.Render(app.Printable(def)) +
			"  " + faintStyle.Render("· used by the AI, the TUI and the CLI when a role names no "+noun) + "\n")
	} else if len(s.conns) > 0 {
		b.WriteString(faintStyle.Render("★ no default on this machine: press enter on a connection to make it the default") + "\n")
	}
	if len(s.settings) > 0 {
		b.WriteString("\n" + titleStyle.Render("Settings") + "  " + dimStyle.Render("module-wide · e edits them") + "\n")
		for _, st := range s.settings {
			if st.Name == s.field+"s" {
				continue // the connections are listed above
			}
			v := st.Current
			if v == "" {
				b.WriteString("  " + dimStyle.Render(fmt.Sprintf("%-24s", st.Name)) + faintStyle.Render("(not set)") + "\n")
				continue
			}
			b.WriteString("  " + dimStyle.Render(fmt.Sprintf("%-24s", st.Name)) + app.Printable(trunc(v, 60)) + "\n")
		}
	}
	return b.String(), hints("enter", "make default", "c", "connect", "d", "disconnect", "e", "edit", "r", "re-check", "esc", "back")
}

func aOrAn(s string) string {
	if s != "" && strings.ContainsRune("AEIOUaeiou", rune(s[0])) {
		return "an"
	}
	return "a"
}

func init() { register(settingsModule{}) }
