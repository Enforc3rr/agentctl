package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
)

type whoState struct {
	query   string
	holders []app.PermHolder
	offset  int
}

type whoMsg struct {
	f       *form
	query   string
	holders []app.PermHolder
	err     error
}

// newWhoForm asks for a permission and looks up which roles and agents hold it.
func (m *Model) newWhoForm() {
	f := newForm("Who has a permission?")
	f.intro = []string{"Finds the roles that grant it and the agents bound to them. * matches any run of characters."}
	f.add("permission", "s3:GetObject", "an id as shown by the catalogue, e.g. s3:Get* or roles/storage.objectViewer", true)
	f.submit = func() tea.Cmd {
		q, a := f.value(0), m.app
		f.busy = true
		return m.startBusy("searching…", func() tea.Msg {
			h, err := a.WhoHas(q, "")
			return whoMsg{f, q, h, err}
		})
	}
	m.form = f
}

func (m *Model) onWho(msg whoMsg) (tea.Model, tea.Cmd) {
	m.clearBusy("searching…")
	if m.form != msg.f {
		return m, nil // closed while searching: nothing to show
	}
	if msg.err != nil {
		msg.f.busy = false
		msg.f.err = msg.err.Error()
		return m, nil
	}
	m.form = nil
	m.screen = scrWho
	m.who = whoState{query: msg.query, holders: msg.holders}
	return m, nil
}

func (m *Model) whoLines() []string {
	var lines, skipped []string
	for _, h := range m.who.holders {
		if h.Error != "" {
			skipped = append(skipped, fmt.Sprintf("%s (%s)", h.Role, h.Error))
			continue
		}
		lines = append(lines, headStyle.Render(fmt.Sprintf("[%s] role %s", strings.ToUpper(h.Module), h.Role))+dimStyle.Render(" grants "+strings.Join(h.Matched, ", ")))
		if len(h.Agents) == 0 {
			lines = append(lines, "    "+dimStyle.Render("no agents bound"))
		}
		for _, ag := range h.Agents {
			l := "    agent " + ag.Name
			if ag.Expiry != "" {
				l += dimStyle.Render("  (" + ag.Expiry + ")")
			}
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		lines = append(lines, dimStyle.Render("No role grants "+m.who.query+"."))
	}
	if len(skipped) > 0 {
		lines = append(lines, "", errStyle.Render(fmt.Sprintf("skipped %d role(s): %s", len(skipped), strings.Join(skipped, "; "))))
	}
	return lines
}

func (m *Model) whoKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.screen = scrRoles
	case "up", "k":
		if m.who.offset > 0 {
			m.who.offset--
		}
	case "down", "j":
		if m.who.offset < len(m.whoLines())-1 {
			m.who.offset++
		}
	}
	return m, nil
}

func (m *Model) whoView() (string, string) {
	lines := m.whoLines()
	off := min(m.who.offset, len(lines)-1)
	head := titleStyle.Render("Who has "+m.who.query) + "\n\n"
	return head + strings.Join(lines[off:], "\n"), hints("↑/↓", "scroll", "esc", "back")
}
