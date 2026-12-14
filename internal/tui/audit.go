package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

type auditState struct{ offset int }

func (m *Model) auditKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	n := 0
	if m.st != nil {
		n = len(m.st.Audit)
	}
	switch k.String() {
	case "esc":
		m.screen = scrAgents
	case "up", "k":
		if m.audit.offset > 0 {
			m.audit.offset--
		}
	case "down", "j":
		if m.audit.offset < n-1 {
			m.audit.offset++
		}
	case "r":
		return m, loadCmd(m.app)
	}
	return m, nil
}

func (m *Model) auditView() (string, string) {
	foot := hints("↑/↓", "scroll", "r", "refresh", "esc", "back")
	if m.st == nil {
		return "loading…", foot
	}
	if len(m.st.Audit) == 0 {
		return dimStyle.Render("The audit log is empty."), foot
	}
	var b strings.Builder
	b.WriteString(headStyle.Render("  "+pad("TIME", 19)+"  "+pad("ACTOR", 12)+"  "+pad("ACTION", 14)+"  "+pad("TARGET", 24)+"  DETAIL") + "\n")
	visible := m.bodyHeight() - 1
	// Newest first.
	for i, shown := len(m.st.Audit)-1-m.audit.offset, 0; i >= 0 && shown < visible; i, shown = i-1, shown+1 {
		e := m.st.Audit[i]
		line := "  " + dimStyle.Render(pad(e.Time.Local().Format("2006-01-02 15:04:05"), 19)) + "  " + pad(e.Actor, 12) + "  " +
			keyStyle.Render(pad(e.Action, 14)) + "  " + pad(e.Target, 24) + "  " + dimStyle.Render(trunc(e.Detail, m.width-79))
		b.WriteString(line + "\n")
	}
	return b.String(), foot
}

func init() {
	register(ScreenFuncs{
		Id: scrAudit, Name: "audit log",
		InitFn: func(m *Model) tea.Cmd { m.audit.offset = 0; return nil },
		KeyFn:  func(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) { return m.auditKey(k) },
		ViewFn: func(m *Model) (string, string) { return m.auditView() },
		Opens:  []OpenKey{{Key: "a"}},
	})
}
