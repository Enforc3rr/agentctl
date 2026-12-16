package tui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// Plugins: modules in the workspace modules/ folder do not run on this
// machine until you have trusted them (agentctl module trust).

const scrPlugins screen = "plugins"

func init() {
	registerList(&listScreen{
		id: scrPlugins, title: "plugins", empty: "No plugins", emptySub: "Plugins live in the workspace modules/ folder.",
		opens: []OpenKey{{Key: "I"}},
		help:  []HelpRow{{"More", "I", "plugins: trust a workspace plugin on this machine (shows path and sha256)"}},
		load: func(m *Model) (listResult, error) {
			res := listResult{head: []string{"NAME", "TRUST", "SHA256", "PATH"}}
			for _, p := range m.app.PluginInfos() {
				trust := "no"
				switch {
				case !p.InWork:
					trust = "on PATH"
				case p.Trusted:
					trust = "trusted"
				}
				h := p.SHA256
				if len(h) > 16 {
					h = h[:16]
				}
				res.rows = append(res.rows, []string{p.Name, trust, h, m.shortPaths(p.Path)})
				res.data = append(res.data, p)
			}
			res.info = []string{dimStyle.Render("Read a plugin before you trust it: it runs with your cloud credentials. Trust is per machine and ends when the file changes."), ""}
			return res, nil
		},
		actions: []listAction{{key: "t", label: "trust", run: func(m *Model, d any) tea.Cmd {
			p := d.(app.PluginInfo)
			switch {
			case !p.InWork:
				m.setFlash(true, "%s is on your PATH: always trusted.", p.Name)
				return nil
			case p.Trusted:
				m.setFlash(true, "%s is already trusted (its file has not changed).", p.Name)
				return nil
			}
			if len(p.SHA256) < 16 {
				m.setFlash(false, "cannot read %s to hash it", p.Path)
				return nil
			}
			m.confirmModal("Trust plugin "+p.Name+"?", []string{
				"path:   " + p.Path,
				"sha256: " + p.SHA256,
				"",
				"It will run on this machine with the credentials of the roles that use it.",
			}, "trust", func() tea.Cmd {
				return m.listOp(scrPlugins, "trusting "+p.Name+"…", "Trusted plugin "+p.Name+" (sha256 "+p.SHA256[:16]+").", func() error {
					_, err := m.app.TrustModuleHash(p.Name, p.SHA256)
					return err
				})
			})
			return nil
		}}},
	}, "Plugins: trust a workspace plugin", "Modules")
}
