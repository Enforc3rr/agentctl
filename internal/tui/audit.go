package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

type auditState struct {
	offset int
	f      app.AuditFilter
}

// shown is the audit log after the filter, oldest first.
func (m *Model) auditShown() []model.AuditEntry {
	if m.st == nil {
		return nil
	}
	return app.FilterAudit(m.st.Audit, m.audit.f, time.Now())
}

func (m *Model) auditFilterForm() {
	f := newForm("Filter the audit log")
	f.intro = []string{"Empty fields match everything."}
	f.add("agent", "", "entries about this agent or its roles", false).in.SetValue(m.audit.f.Agent)
	f.add("action", "bind", "part of the action name, e.g. bind, secret., team.", false).in.SetValue(m.audit.f.Action)
	since := ""
	if m.audit.f.Since > 0 {
		since = m.audit.f.Since.String()
	}
	f.add("since", "24h", "only newer entries: a duration like 90m, 24h or 168h", false).in.SetValue(since)
	lim := ""
	if m.audit.f.Limit > 0 {
		lim = fmt.Sprint(m.audit.f.Limit)
	}
	f.add("last N", "50", "show only the last N matches", false).in.SetValue(lim)
	f.submit = func() tea.Cmd {
		af := app.AuditFilter{Agent: f.value(0), Action: f.value(1)}
		if v := f.value(2); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 {
				f.err = "since: use a positive duration like 90m or 24h"
				return nil
			}
			af.Since = d
		}
		if v := f.value(3); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				f.err = "last N: use a whole number"
				return nil
			}
			af.Limit = n
		}
		m.audit.f, m.audit.offset = af, 0
		m.form = nil
		return nil
	}
	m.form = f
}

func (m *Model) auditKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	n := len(m.auditShown())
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
	case "f":
		m.auditFilterForm()
	case "x":
		m.audit.f, m.audit.offset = app.AuditFilter{}, 0
	case "r":
		return m, loadCmd(m.app)
	}
	return m, nil
}

func (m *Model) auditView() (string, string) {
	foot := hints("↑/↓", "scroll", "f", "filter", "x", "clear filter", "r", "refresh", "esc", "back")
	if m.st == nil {
		return "loading…", foot
	}
	shown := m.auditShown()
	if len(shown) == 0 {
		if len(m.st.Audit) > 0 {
			return dimStyle.Render("No entry matches the filter. Press x to clear it."), foot
		}
		return dimStyle.Render("The audit log is empty."), foot
	}
	var b strings.Builder
	b.WriteString(headStyle.Render("  "+pad("TIME", 19)+"  "+pad("ACTOR", 12)+"  "+pad("ACTION", 14)+"  "+pad("TARGET", 24)+"  DETAIL") + "\n")
	visible := m.bodyHeight() - 1
	// Newest first.
	for i, n := len(shown)-1-m.audit.offset, 0; i >= 0 && n < visible; i, n = i-1, n+1 {
		e := shown[i]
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
		Rows:   []HelpRow{{"More", "f / x", "audit log: filter by agent, action, time and count / clear the filter"}},
	})
}

func init() {
	registerAction(Action{Name: "Audit: filter by agent, action, time", Group: "Audit", Key: "a, f", Run: func(m *Model) tea.Cmd {
		cmd := m.open(scrAudit)
		m.auditFilterForm()
		return cmd
	}})
}
