package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// Sync: does the cloud still match each role's spec (agentctl sync --check),
// apply a binding again, and remove expired bindings (agentctl expire).

const scrSync screen = "sync"

func syncApplyModal(m *Model, d any) tea.Cmd {
	row := d.(app.DriftRow)
	title := "Sync " + row.Agent + " / " + row.Role
	switch row.Status {
	case app.DriftInSync:
		m.setFlash(true, "%s / %s is already in sync.", row.Agent, row.Role)
		return nil
	case app.DriftExpired:
		m.setFlash(false, "%s / %s is expired: press e to remove expired bindings.", row.Agent, row.Role)
		return nil
	case app.DriftError:
		m.setFlash(false, "%s / %s could not be checked: %s", row.Agent, row.Role, row.Error)
		return nil
	}
	body := []string{"Changes:"}
	body = append(body, planLines(row.Changes)...)
	if row.Status == app.DriftIncomplete {
		body = append(body, "An earlier apply failed partway: this finishes it.")
	}
	body = append(body, "", "Apply these changes?")
	m.confirmModal(title, body, "apply", func() tea.Cmd {
		return m.listOp(scrSync, "syncing…", fmt.Sprintf("Synced %s / %s.", row.Agent, row.Role), func() error {
			return m.app.SyncApply(row.Agent, row.Role)
		})
	})
	return nil
}

// expireModal lists the bindings whose time is up and, after a yes, removes
// them and their cloud resources.
func expireModal(m *Model, _ any) tea.Cmd {
	items, err := m.app.ListExpired()
	if err != nil {
		m.setFlash(false, "%v", err)
		return nil
	}
	if len(items) == 0 {
		m.setFlash(true, "No expired bindings.")
		return nil
	}
	body := []string{"These bindings are past their time:"}
	for _, it := range items {
		body = append(body, fmt.Sprintf("  %s / %s (%s, expired %s)", it.Agent, it.Role, it.Module, it.ExpiresAt.Local().Format("2006-01-02 15:04")))
	}
	body = append(body, "", "Unbind them and delete their cloud resources?")
	m.confirmModal("Remove expired bindings", body, "remove", func() tea.Cmd {
		return m.startBusy("removing expired bindings…", func() tea.Msg {
			done := m.app.Expire(items)
			var failed []string
			for _, it := range done {
				if it.Error != "" {
					failed = append(failed, it.Agent+"/"+it.Role+": "+it.Error)
				}
			}
			if len(failed) > 0 {
				return listOpMsg{scrSync, "", fmt.Errorf("%d of %d failed: %s", len(failed), len(done), strings.Join(failed, "; "))}
			}
			return listOpMsg{scrSync, fmt.Sprintf("Removed %d expired binding(s).", len(done)), nil}
		})
	})
	return nil
}

func init() {
	registerList(&listScreen{
		id: scrSync, title: "sync", empty: "No bindings to check.",
		opens: []OpenKey{{Key: "Y"}},
		help: []HelpRow{
			{"More", "Y", "sync: drift of every binding; a applies one, e removes expired bindings"},
		},
		load: func(m *Model) (listResult, error) {
			rows, err := m.app.SyncCheck("", "")
			if err != nil {
				return listResult{}, err
			}
			res := listResult{head: []string{"AGENT", "ROLE", "MODULE", "STATUS", "CHANGES"}}
			drift := 0
			for _, r := range rows {
				var ch []string
				for _, c := range r.Changes {
					ch = append(ch, c.Op+" "+c.Resource)
				}
				text := strings.Join(ch, ", ")
				if r.Error != "" {
					text = r.Error
				}
				if r.Status != app.DriftInSync {
					drift++
				}
				res.rows = append(res.rows, []string{r.Agent, r.Role, r.Module, r.Status, text})
				res.data = append(res.data, r)
			}
			res.info = []string{headStyle.Render(fmt.Sprintf("%d of %d binding(s) need attention", drift, len(rows))), ""}
			return res, nil
		},
		styleRow: func(row []string) func(string) string {
			st := okStyle
			switch row[3] {
			case app.DriftDrift, app.DriftIncomplete, app.DriftExpired:
				st = warnStyle
			case app.DriftError:
				st = errStyle
			}
			return func(s string) string { return st.Render(s) }
		},
		actions: []listAction{
			{key: "a", label: "apply", run: syncApplyModal},
			{key: "e", label: "remove expired", global: true, run: expireModal},
		},
	}, "Sync: drift of every binding", "Maintenance")
	registerAction(Action{Name: "Expire: remove expired bindings", Group: "Maintenance", Key: "Y, e", Run: func(m *Model) tea.Cmd {
		cmd := m.open(scrSync)
		expireModal(m, nil)
		return cmd
	}})
}
