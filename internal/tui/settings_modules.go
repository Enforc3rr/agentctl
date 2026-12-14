package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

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
	return []HelpRow{{"Settings", "enter / e", "configure the module (form from its own config keys; saving runs its check)"}, {"Settings", "c", "run the module's check again"}}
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
	case "enter", "e":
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
	b.WriteString(titleStyle.Render("Modules") + "\n")
	b.WriteString(dimStyle.Render("Connect the clouds and services agents get permissions in.") + "\n\n")
	if !s.loaded {
		b.WriteString(m.spin.View() + " loading…\n")
		return b.String(), hints("esc", "back")
	}
	for i, r := range s.rows {
		cur := "  "
		if i == s.cursor {
			cur = selStyle.Render("▸ ")
		}
		conf := dimStyle.Render("not configured")
		if r.configured {
			conf = okStyle.Render("configured")
		}
		extra := ""
		if r.untrusted {
			extra = warnStyle.Render("  untrusted: agentctl module trust " + r.name)
		}
		b.WriteString(fmt.Sprintf("%s%s %s  %s%s\n", cur, pad(r.name, 12), pad(r.source, 9), pad(conf, 14), extra))
	}
	// Results of the checks, with the fix hint of a failure.
	var shown bool
	for _, r := range s.rows {
		res, ok := s.checks[r.name]
		switch {
		case s.pending[r.name]:
			b.WriteString("\n" + m.spin.View() + " checking " + r.name + "…")
		case ok:
			if !shown {
				b.WriteString("\n")
				shown = true
			}
			switch res.Status {
			case app.CheckOK:
				b.WriteString(okStyle.Render("ok   "+r.name) + "  " + res.Message + "\n")
			default:
				b.WriteString(errStyle.Render(res.Status+" "+r.name) + "  " + res.Message + "\n")
				if res.Hint != "" {
					b.WriteString(dimStyle.Render("     fix: "+res.Hint) + "\n")
				}
			}
		}
	}
	return b.String(), hints("enter", "configure", "c", "check", "esc", "back", "?", "help", "q", "agents")
}

func init() { register(settingsModules{}) }
