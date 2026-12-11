package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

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
	return b.String(), hints("type", "search", "↑/↓", "move", "esc", "clear / back")
}
