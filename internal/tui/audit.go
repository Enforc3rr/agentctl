package tui

import (
	"fmt"
	"strconv"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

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
	case "f", "/":
		m.auditFilterForm()
	case "x":
		m.audit.f, m.audit.offset = app.AuditFilter{}, 0
	case "r":
		return m, loadCmd(m.app)
	}
	return m, nil
}

func (m *Model) auditView() (string, string) {
	foot := hints("/", "filter", "x", "clear filter", "↑/↓", "scroll", "r", "refresh", "esc", "back")
	if m.st == nil {
		return dimStyle.Render("loading…"), foot
	}
	shown := m.auditShown()
	if len(shown) == 0 {
		if len(m.st.Audit) > 0 {
			return m.emptyState("No entry matches", "The filter hides every entry.", "x", "clear filter"), foot
		}
		return m.emptyState("The audit log is empty", "Every change agentctl makes, such as creating an agent or giving a role, is recorded here.", "", ""), foot
	}
	var rows [][]string
	for i := len(shown) - 1 - m.audit.offset; i >= 0; i-- {
		e := shown[i]
		rows = append(rows, []string{e.Time.Local().Format("2006-01-02 15:04:05"), e.Actor, e.Action, e.Target, e.Detail})
	}
	return m.table(tableSpec{
		id: "audit", head: []string{"Time", "Actor", "Action", "Target", "Detail"}, rows: rows,
		max: []int{19, 12, 14, 24, 80}, sel: -1, visible: max(1, m.bodyHeight()),
		cell: func(r, c int, txt string, base lipgloss.Style) string {
			switch c {
			case 1, 3:
				return base.Render(txt)
			case 2:
				return base.Foreground(accent).Render(txt)
			}
			return base.Foreground(muted).Render(txt)
		},
	}), foot
}

func init() {
	register(ScreenFuncs{
		Id: scrAudit, Name: "audit log", SummaryFn: func(m *Model) string {
			if m.st == nil {
				return ""
			}
			if n := len(m.auditShown()); n != len(m.st.Audit) {
				return fmt.Sprintf("%d of %d entries", n, len(m.st.Audit))
			}
			return plural(len(m.st.Audit), "entry", "entries")
		},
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
