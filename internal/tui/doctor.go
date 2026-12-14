package tui

import (
	"context"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// Doctor: every `agentctl doctor` check with its fix hint.

const scrDoctor screen = "doctor"

func init() {
	registerList(&listScreen{
		id: scrDoctor, title: "doctor", empty: "No results.",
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
				res.rows = append(res.rows, []string{r.Status, r.Check, r.Message})
				res.data = append(res.data, r)
			}
			res.info = []string{headStyle.Render(plural(fails, "failure", "failures") + ", " + plural(warns, "warning", "warnings")), ""}
			return res, nil
		},
		styleRow: func(row []string) func(string) string {
			st := statusStyle(row[0])
			switch row[0] {
			case app.DocFail:
				st = errStyle
			case app.DocWarn:
				st = warnStyle
			case app.DocOK:
				st = okStyle
			default:
				st = dimStyle
			}
			return func(s string) string { return st.Render(s) }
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
