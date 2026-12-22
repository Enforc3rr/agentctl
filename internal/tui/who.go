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
	seq     int // id of the latest search; older results are stale
}

type whoMsg struct {
	f       *form
	seq     int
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
		m.who.seq++
		seq := m.who.seq
		return m.startBusy("searching…", func() tea.Msg {
			h, err := a.WhoHas(q, "")
			return whoMsg{f, seq, q, h, err}
		})
	}
	m.form = f
}

func (m *Model) onWho(msg whoMsg) (tea.Model, tea.Cmd) {
	if msg.seq != m.who.seq || m.form != msg.f {
		// Closed while searching, or a newer search started: not ours to show
		// or to clear the spinner for.
		if msg.seq == m.who.seq {
			m.clearBusy("searching…")
		}
		return m, nil
	}
	m.clearBusy("searching…")
	if msg.err != nil {
		msg.f.busy = false
		msg.f.err = msg.err.Error()
		return m, nil
	}
	m.form = nil
	m.screen = scrWho
	m.who = whoState{query: msg.query, holders: msg.holders, seq: msg.seq}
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
			note := ag.Expiry
			if ag.Incomplete {
				note = strings.TrimLeft(note+"; incomplete: run `agentctl bind "+ag.Name+" "+h.Role+"` again", "; ")
			}
			if note != "" {
				l += dimStyle.Render("  (" + note + ")")
			}
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		msg := "No role grants " + m.who.query + "."
		if len(skipped) > 0 {
			msg = fmt.Sprintf("No role grants %s (%d role(s) skipped, see below).", m.who.query, len(skipped))
		}
		lines = append(lines, dimStyle.Render(msg))
	}
	if len(skipped) > 0 {
		lines = append(lines, "", errStyle.Render(fmt.Sprintf("Skipped %d role(s) that could not be checked:", len(skipped))))
		for _, s := range skipped {
			lines = append(lines, errStyle.Render("  - "+s))
		}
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

func init() {
	register(ScreenFuncs{
		Id: scrWho, Name: "who has", NoTitle: true, LeadHeadOn: true,
		KeyFn:  func(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) { return m.whoKey(k) },
		ViewFn: func(m *Model) (string, string) { return m.whoView() },
		MsgFn: func(m *Model, msg tea.Msg) (tea.Cmd, bool) {
			if w, ok := msg.(whoMsg); ok {
				_, cmd := m.onWho(w)
				return cmd, true
			}
			return nil, false
		},
	})
}
