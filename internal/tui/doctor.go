package tui

import (
	"context"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// Doctor: every `agentctl doctor` check with its fix hint.

const scrDoctor screen = "doctor"

func init() {
	registerList(&listScreen{
		id: scrDoctor, title: "doctor", empty: "No results yet", emptySub: "Press r to run the health check.",
		opens: []OpenKey{{Key: "H"}},
		help:  []HelpRow{{"More", "H", "health check (doctor): identity, workspace, modules, runtimes, with fix hints"}},
		load: func(m *Model) (listResult, error) {
			res := listResult{head: []string{"STATUS", "CHECK", "MESSAGE"}}
			ver := m.app.Version
			if ver == "" {
				ver = "dev"
			}
			out := app.RunDoctor(context.Background(), ver)
			fails, warns := 0, 0
			for _, r := range out {
				switch r.Status {
				case app.DocFail:
					fails++
				case app.DocWarn:
					warns++
				}
				res.rows = append(res.rows, []string{mark(r.Status) + " " + r.Status, r.Check, r.Message})
				res.data = append(res.data, r)
			}
			res.info = []string{headStyle.Render(plural(fails, "failure", "failures") + ", " + plural(warns, "warning", "warnings")), ""}
			return res, nil
		},
		tone: func(row []string) (int, lipgloss.AdaptiveColor, bool) {
			switch {
			case strings.HasSuffix(row[0], app.DocFail):
				return 0, badCol, true
			case strings.HasSuffix(row[0], app.DocWarn):
				return 0, warnCol, true
			case strings.HasSuffix(row[0], app.DocOK):
				return 0, okColor, true
			}
			return 0, faint, true
		},
		detail: func(d any) []string {
			r := d.(app.CheckResult)
			lines := []string{headStyle.Render(r.Check + ": " + r.Status), "  " + r.Message}
			if r.Hint != "" {
				lines = append(lines, "  "+keyStyle.Render("fix: ")+r.Hint)
			}
			return lines
		},
	}, "Doctor: check identity, workspace, modules", "Health")
}
