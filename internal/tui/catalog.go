package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/module"
)

type catalogState struct {
	stage         int // 0 = pick module, 1 = search
	modules       []module.Info
	modulesLoaded bool
	modCursor     int
	module        string
	all, shown    []module.Permission
	loading       bool
	err           error
	input         textinput.Model
	cursor        int
	offset        int
}

func (c *catalogState) refilter() {
	c.shown = module.Filter(c.all, c.input.Value())
	if c.cursor >= len(c.shown) {
		c.cursor = len(c.shown) - 1
	}
	if c.cursor < 0 {
		c.cursor = 0
	}
}

func (m *Model) catalogKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	c := &m.cat
	if c.stage == 0 {
		switch k.String() {
		case "esc":
			m.screen = scrAgents
		case "up", "k":
			if c.modCursor > 0 {
				c.modCursor--
			}
		case "down", "j":
			if c.modCursor < len(c.modules)-1 {
				c.modCursor++
			}
		case "enter":
			if c.modCursor < len(c.modules) {
				c.module = c.modules[c.modCursor].Name
				c.stage = 1
				c.all, c.shown, c.err = nil, nil, nil
				c.cursor, c.offset = 0, 0
				c.loading = true
				c.input.SetValue("")
				return m, tea.Batch(c.input.Focus(), catalogCmd(m.app, c.module), m.spin.Tick)
			}
		}
		return m, nil
	}
	switch k.String() {
	case "enter":
		return m.pickRole()
	case "esc":
		if c.input.Focused() && c.input.Value() != "" {
			c.input.SetValue("")
			c.refilter()
			return m, nil
		}
		c.stage = 0
		c.input.Blur()
		return m, nil
	case "up":
		if c.cursor > 0 {
			c.cursor--
		}
		return m, nil
	case "down":
		if c.cursor < len(c.shown)-1 {
			c.cursor++
		}
		return m, nil
	case "pgup":
		c.cursor -= m.bodyHeight() - 4
		c.refilter()
		return m, nil
	case "pgdown":
		c.cursor += m.bodyHeight() - 4
		if c.cursor >= len(c.shown) {
			c.cursor = len(c.shown) - 1
		}
		c.refilter()
		return m, nil
	}
	var cmd tea.Cmd
	c.input, cmd = c.input.Update(k)
	c.refilter()
	return m, cmd
}

func (m *Model) catalogView() (string, string) {
	c := &m.cat
	var b strings.Builder
	if c.stage == 0 {
		b.WriteString(titleStyle.Render("Permission catalogue") + dimStyle.Render("  pick a module") + "\n\n")
		if !c.modulesLoaded {
			b.WriteString(m.spin.View() + " loading modules…\n")
		} else if len(c.modules) == 0 {
			b.WriteString(dimStyle.Render("No modules available.") + "\n")
		}
		for i, in := range c.modules {
			src := ""
			if in.External {
				src = " (plugin)"
			}
			line := pad(in.Name+src, 22) + "  " + dimStyle.Render(trunc(in.Description, m.width-28))
			if i == c.modCursor {
				b.WriteString(selStyle.Render("> "+pad(in.Name+src, 22)) + "  " + dimStyle.Render(trunc(in.Description, m.width-28)) + "\n")
			} else {
				b.WriteString("  " + line + "\n")
			}
		}
		return b.String(), hints("↑/↓", "move", "enter", "open", "esc", "back")
	}
	b.WriteString(titleStyle.Render("Catalogue: "+c.module) + "\n")
	b.WriteString(c.input.View() + "\n")
	switch {
	case c.loading:
		b.WriteString(m.spin.View() + " loading permissions…\n")
	case c.err != nil:
		b.WriteString(errStyle.Render("error: "+c.err.Error()) + "\n")
	default:
		b.WriteString(dimStyle.Render(fmt.Sprintf("%d of %d permissions", len(c.shown), len(c.all))) + "\n")
	}
	visible := m.bodyHeight() - 3
	if visible < 1 {
		visible = 1
	}
	if c.cursor < c.offset {
		c.offset = c.cursor
	}
	if c.cursor >= c.offset+visible {
		c.offset = c.cursor - visible + 1
	}
	idW := 0
	for _, p := range c.shown {
		if len(p.ID) > idW {
			idW = len(p.ID)
		}
	}
	if idW > 50 {
		idW = 50
	}
	for i := c.offset; i < len(c.shown) && i < c.offset+visible; i++ {
		p := c.shown[i]
		d := p.Title
		if d == "" {
			d = p.Description
		}
		rest := m.width - idW - 16
		line := pad(p.ID, idW) + "  " + pad(p.Kind, 8) + "  "
		if i == c.cursor {
			b.WriteString(selStyle.Render("> "+line) + dimStyle.Render(trunc(d, rest)) + "\n")
		} else {
			b.WriteString("  " + line + dimStyle.Render(trunc(d, rest)) + "\n")
		}
	}
	return b.String(), hints("type", "search", "↑/↓", "move", "enter", "add to role", "esc", "clear / back")
}

// pickRole opens a list of the roles of the catalogue's module; choosing one
// adds the highlighted permission to it.
func (m *Model) pickRole() (tea.Model, tea.Cmd) {
	c := &m.cat
	if c.loading || c.cursor >= len(c.shown) || m.st == nil {
		return m, nil
	}
	perm := c.shown[c.cursor].ID
	md := &modal{title: "Add " + perm + " to which role?", list: true}
	for _, r := range m.st.Roles {
		if r.Module != c.module {
			continue
		}
		name := r.Name
		key := ""
		if n := len(md.opts) + 1; n <= 9 {
			key = fmt.Sprint(n)
		}
		md.opts = append(md.opts, option{key, name, func() tea.Cmd {
			return m.startBusy("adding…", addPermCmd(m.app, name, perm))
		}})
	}
	if len(md.opts) == 0 {
		m.setFlash(true, "no %s roles yet: create one with agentctl role create", c.module)
		return m, nil
	}
	m.modal = md
	return m, nil
}

func addPermCmd(a *app.App, role, perm string) tea.Cmd {
	return func() tea.Msg {
		_, bound, err := a.EditRolePermissions(role, []string{perm}, nil)
		if err != nil {
			return opMsg{err: err}
		}
		text := fmt.Sprintf("Added %s to %s", perm, role)
		if bound > 0 {
			text += fmt.Sprintf(": run sync to apply to %d bound agent(s)", bound)
		}
		return opMsg{text: text}
	}
}

func init() {
	register(ScreenFuncs{
		Id: scrCatalog, Name: "catalogue",
		InitFn: func(m *Model) tea.Cmd {
			m.cat.stage = 0
			if !m.cat.modulesLoaded {
				return modulesCmd(m.app)
			}
			return nil
		},
		KeyFn:  func(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) { return m.catalogKey(k) },
		ViewFn: func(m *Model) (string, string) { return m.catalogView() },
		Opens:  []OpenKey{{Key: "c"}},
		Rows:   []HelpRow{{"Catalogue", "enter", "add the permission to a role of that module"}},
		TypeFn: func(m *Model) bool { return m.cat.stage == 1 && m.cat.input.Focused() },
		MsgFn: func(m *Model, msg tea.Msg) (tea.Cmd, bool) {
			switch msg := msg.(type) {
			case modulesMsg:
				m.cat.modules = msg.infos
				m.cat.modulesLoaded = true
			case catalogMsg:
				if msg.module == m.cat.module {
					m.cat.loading = false
					m.cat.all, m.cat.err = msg.perms, msg.err
					m.cat.refilter()
				}
			default:
				return nil, false
			}
			return nil, true
		},
		OtherFn: func(m *Model, msg tea.Msg) tea.Cmd {
			if m.cat.stage != 1 {
				return nil
			}
			var cmd tea.Cmd
			m.cat.input, cmd = m.cat.input.Update(msg)
			return cmd
		},
	})
}
