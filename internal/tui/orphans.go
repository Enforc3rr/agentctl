package tui

import (
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// Orphans: cloud resources kept from deleted agents (agentctl orphan list/purge).

const scrOrphans screen = "orphans"

func init() {
	registerList(&listScreen{
		id: scrOrphans, title: "orphans", empty: "No orphans", emptySub: "Nothing is left in the cloud from deleted agents.",
		opens: []OpenKey{{Key: "O"}},
		help:  []HelpRow{{"More", "O", "orphans: resources kept from deleted agents; p purges one"}},
		load: func(m *Model) (listResult, error) {
			st, err := m.app.Load()
			if err != nil {
				return listResult{}, err
			}
			res := listResult{head: []string{"ID", "MODULE", "ROLE", "FORMER AGENT", "SINCE", "RESOURCES"}}
			for _, o := range st.Orphans {
				var kv []string
				for k, v := range o.State {
					kv = append(kv, k+"="+v)
				}
				sort.Strings(kv)
				res.rows = append(res.rows, []string{o.ID, o.Module, o.RoleName, o.FormerAgent, o.OrphanedAt.Format("2006-01-02"), strings.Join(kv, " ")})
				res.data = append(res.data, o)
			}
			res.info = []string{dimStyle.Render("A new agent can adopt these with `agentctl bind AGENT ROLE --adopt ID`."), ""}
			return res, nil
		},
		actions: []listAction{{key: "p", label: "purge", run: func(m *Model, d any) tea.Cmd {
			o := d.(*model.Orphan)
			m.confirmModal("Purge "+o.ID+"?", []string{
				"This deletes the cloud resources of " + o.FormerAgent + " / " + o.RoleName + " (" + o.Module + "):",
				"it cannot be undone.",
			}, "purge", func() tea.Cmd {
				return m.listOp(scrOrphans, "purging "+o.ID+"…", "Purged "+o.ID+".", func() error { return m.app.PurgeOrphan(o.ID) })
			})
			return nil
		}}},
	}, "Orphans: kept cloud resources", "Maintenance")
}
