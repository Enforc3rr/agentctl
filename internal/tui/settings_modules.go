package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// Module settings: one form per module, built from the module's own config
// keys (module.Info().Config, the data `agentctl module info` prints), so
// plugins get a form too. Saving writes agentctl.yaml through the same app
// function as `config set`, then runs the module's doctor check and shows it
// inline.
type modRow struct {
	name, desc, source string
	configured         bool
	untrusted          bool
	// connections: -1 when the module has none (no Connector), else how many;
	// def is the default on this machine, "name  label rest" ("" when none).
	connections int
	def         string
}

type setModulesState struct {
	cursor  int
	rows    []modRow
	loaded  bool
	checks  map[string]app.ModuleCheck
	pending map[string]bool // checks running
}

type (
	modRowsMsg  struct{ rows []modRow }
	modCheckMsg struct {
		name string
		res  app.ModuleCheck
	}
)

func modState(m *Model) *setModulesState {
	return stateOf(m, scrSetModules, func() *setModulesState {
		return &setModulesState{checks: map[string]app.ModuleCheck{}, pending: map[string]bool{}}
	})
}

func modRowsCmd(a *app.App) tea.Cmd {
	return func() tea.Msg {
		var rows []modRow
		for _, mod := range a.Modules() {
			in := mod.Info()
			r := modRow{name: in.Name, desc: in.Description, source: "built-in", configured: len(a.WS.ModuleConfig(in.Name)) > 0, untrusted: app.IsUntrusted(mod)}
			if in.External {
				r.source = "plugin"
			}
			r.connections = -1
			if a.HasConnections(in.Name) {
				r.connections = 0
				if conns, err := a.Connections(in.Name); err == nil {
					r.connections = len(conns)
					for _, c := range conns {
						if c.Default {
							r.def = c.Name
							if rest := strings.TrimSpace(strings.TrimPrefix(c.Label, c.Name)); rest != "" {
								r.def += "  " + rest
							}
						}
					}
				}
			}
			rows = append(rows, r)
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].name < rows[j].name })
		return modRowsMsg{rows}
	}
}

func modCheckCmd(a *app.App, name string) tea.Cmd {
	return func() tea.Msg {
		mod, err := a.Module(name)
		if err != nil {
			return modCheckMsg{name, app.ModuleCheck{Module: name, Status: app.CheckFail, Message: err.Error()}}
		}
		st, _ := a.Load()
		return modCheckMsg{name, a.CheckModule(context.Background(), st, name, mod)}
	}
}

type settingsModules struct{}

func (settingsModules) ID() screen          { return scrSetModules }
func (settingsModules) Title(*Model) string { return "settings › modules" }
func (settingsModules) Init(m *Model) tea.Cmd {
	s := modState(m)
	s.cursor, s.loaded = 0, false
	return modRowsCmd(m.app)
}
func (settingsModules) Keys() []OpenKey { return nil }
func (settingsModules) Help() []HelpRow {
	return []HelpRow{{"Settings", "enter", "open the module: its connections and the default on this machine (a module without connections opens its settings form)"}, {"Settings", "e", "edit the module's settings (form from its own config keys; saving runs its check)"}, {"Settings", "c", "run the module's check again"}}
}

func (settingsModules) Msg(m *Model, msg tea.Msg) (tea.Cmd, bool) {
	s := modState(m)
	switch msg := msg.(type) {
	case modRowsMsg:
		s.rows, s.loaded = msg.rows, true
		if s.cursor >= len(s.rows) {
			s.cursor = max(0, len(s.rows)-1)
		}
		return nil, true
	case modCheckMsg:
		delete(s.pending, msg.name)
		s.checks[msg.name] = msg.res
		return modRowsCmd(m.app), true
	}
	return nil, false
}

func (settingsModules) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := modState(m)
	switch k.String() {
	case "up", "k":
		if s.cursor > 0 {
			s.cursor--
		}
	case "down", "j":
		if s.cursor < len(s.rows)-1 {
			s.cursor++
		}
	case "esc":
		return m, m.open(scrSettings)
	case "enter":
		if s.cursor < len(s.rows) {
			if r := s.rows[s.cursor]; r.connections >= 0 {
				return m, m.openModulePage(r.name)
			}
			return m, m.moduleForm(s.rows[s.cursor])
		}
	case "e":
		if s.cursor < len(s.rows) {
			return m, m.moduleForm(s.rows[s.cursor])
		}
	case "c":
		if s.cursor < len(s.rows) {
			return m, m.runModuleCheck(s.rows[s.cursor].name)
		}
	}
	return m, nil
}

func (m *Model) runModuleCheck(name string) tea.Cmd {
	s := modState(m)
	s.pending[name] = true
	delete(s.checks, name)
	return tea.Batch(modCheckCmd(m.app, name), m.spin.Tick)
}

// moduleForm opens the form for a module: one field per config key.
func (m *Model) moduleForm(r modRow) tea.Cmd {
	if r.untrusted {
		m.setFlash(false, "plugin %s is not trusted on this machine: run `agentctl module trust %s` first", r.name, r.name)
		return nil
	}
	set, err := m.app.ModuleSettings(r.name)
	if err != nil {
		m.setFlash(false, "%v", err)
		return nil
	}
	if len(set) == 0 {
		m.setFlash(false, "module %s has no config keys (it runs on defaults)", r.name)
		return nil
	}
	name := r.name
	f := newForm("Configure " + name)
	f.intro = []string{r.desc, "Writes agentctl.yaml (modules." + name + "). Empty removes a key. Lists and maps are YAML."}
	for _, st := range set {
		hint := st.Description
		if st.Type != "" {
			hint += " [" + st.Type + "]"
		}
		if st.Example != "" {
			hint += " e.g. " + st.Example
		}
		fl := f.add(st.Name, st.Example, hint, st.Required)
		fl.in.SetValue(st.Current)
	}
	f.submit = func() tea.Cmd {
		type change struct{ key, val string }
		var changes []change
		for i, st := range set {
			if v := f.value(i); v != st.Current {
				changes = append(changes, change{st.Name, v})
			}
		}
		if len(changes) == 0 {
			f.err = "nothing changed"
			return nil
		}
		return m.saveCmd(f, "saving modules."+name+"…", fmt.Sprintf("Saved modules.%s (%s). Checking…", name, plural(len(changes), "key", "keys")), func() error {
			for _, c := range changes {
				if err := m.app.SetModuleSetting(name, c.key, c.val); err != nil {
					return fmt.Errorf("%s: %w", c.key, err)
				}
			}
			return nil
		}, func(m *Model) tea.Cmd { return m.runModuleCheck(name) })
	}
	m.form = f
	return nil
}

func (settingsModules) View(m *Model) (string, string) {
	s := modState(m)
	var b strings.Builder
	b.WriteString(dimStyle.Render("Where agents get permissions. ★ is the connection agentctl and the AI use on this machine.") + "\n\n")
	if !s.loaded {
		b.WriteString(m.spin.View() + " " + dimStyle.Render("loading…") + "\n")
		return b.String(), hints("esc", "back")
	}
	var rows [][]string
	for _, r := range s.rows {
		conf := "○ not configured"
		if r.configured {
			conf = "● configured"
		}
		note := ""
		if r.source == "plugin" {
			note = "plugin"
		}
		if r.untrusted {
			note = "untrusted: agentctl module trust " + r.name
		}
		count, def := "—", "no connections"
		if r.connections >= 0 {
			count, def = fmt.Sprint(r.connections), "none: press enter to connect one"
			if r.def != "" {
				def = "★ " + r.def
			}
		}
		rows = append(rows, []string{app.ModuleLabel(r.name), count, def, conf, note})
	}
	off := 0
	b.WriteString(m.table(tableSpec{
		id: "settings-modules", head: []string{"Module", "Connections", "Default on this machine", "Status", "Note"}, rows: rows, max: []int{14, 11, 40, 16, 40},
		sel: s.cursor, offset: &off, visible: max(1, m.bodyHeight()-8),
		cell: func(r, c int, txt string, base lipgloss.Style) string {
			switch c {
			case 0:
				return base.Render(txt)
			case 2:
				switch {
				case strings.HasPrefix(txt, "★"):
					return base.Foreground(warnCol).Render("★") + base.Render(strings.TrimPrefix(txt, "★"))
				case s.rows[r].connections < 0:
					return base.Foreground(faint).Render(txt)
				}
				return base.Foreground(muted).Render(txt)
			case 3:
				if s.rows[r].configured {
					return base.Foreground(okColor).Render(txt)
				}
				return base.Foreground(faint).Render(txt)
			case 4:
				return base.Foreground(warnCol).Render(txt)
			}
			return base.Foreground(muted).Render(txt)
		},
	}))
	var none []string
	for _, r := range s.rows {
		if r.connections < 0 {
			none = append(none, app.ModuleLabel(r.name))
		}
	}
	foot := "Each module decides whether it has connections and how you add them."
	switch len(none) {
	case 0:
	case 1:
		foot += " " + none[0] + " has none."
	case 2:
		foot += " " + none[0] + " and " + none[1] + " have none."
	default:
		foot += " " + strings.Join(none[:2], ", ") + " and " + fmt.Sprint(len(none)-2) + " more have none."
	}
	b.WriteString("\n" + faintStyle.Render(trunc(foot, max(20, m.width-2*gutter))) + "\n")
	// Results of the checks, with the fix hint of a failure.
	var shown bool
	for _, r := range s.rows {
		res, ok := s.checks[r.name]
		switch {
		case s.pending[r.name]:
			b.WriteString("\n" + m.spin.View() + " " + dimStyle.Render("checking "+r.name+"…"))
		case ok:
			if !shown {
				b.WriteString("\n")
				shown = true
			}
			switch res.Status {
			case app.CheckOK:
				b.WriteString(okStyle.Render("✓ "+r.name) + "  " + dimStyle.Render(res.Message) + "\n")
			default:
				b.WriteString(errStyle.Render("✕ "+r.name) + "  " + dimStyle.Render(res.Status+": "+res.Message) + "\n")
				if res.Hint != "" {
					b.WriteString(dimStyle.Render("     fix: "+res.Hint) + "\n")
				}
			}
		}
	}
	return b.String(), hints("enter", "open", "e", "edit settings", "c", "check", "esc", "back")
}

func init() { register(settingsModules{}) }
