package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// Team: who can decrypt the workspace (agentctl team list/add/remove, whoami).

const scrTeam screen = "team"

func (m *Model) teamAddForm() {
	f := newForm("Add a team member")
	f.intro = []string{"They send you the public key from their TUI team screen or `agentctl keygen`."}
	f.add("name", "alice", "the name shown in the audit log", true)
	f.add("public key", "age1…", "starts with age1; it is public, not a secret", true)
	id := scrTeam
	f.submit = func() tea.Cmd {
		name, key := f.value(0), f.value(1)
		f.busy = true
		return m.startBusy("adding "+name+"…", func() tea.Msg {
			err := m.app.TeamAdd(name, key)
			return formDoneMsg{f: f, id: id, text: "Added " + name + ". Commit agentctl.yaml and state.age so they can pull it.", err: err}
		})
	}
	m.form = f
}

func teamRemoveModal(m *Model, d any) tea.Cmd {
	name := d.(string)
	m.confirmModal("Remove "+name+"?", []string{
		"The state is re-encrypted without them. They can still read old copies",
		"from git history, so rotate any secrets they could see.",
	}, "remove", func() tea.Cmd {
		return m.startBusy("removing "+name+"…", func() tea.Msg {
			secrets, self, err := m.app.TeamRemove(name)
			text := "Removed " + name + "."
			if len(secrets) > 0 {
				text += " Rotate secrets they could read: " + strings.Join(secrets, ", ")
			}
			if self {
				text += " You removed yourself: you lose access now."
			}
			return listOpMsg{scrTeam, text, err}
		})
	})
	return nil
}

func init() {
	registerList(&listScreen{
		id: scrTeam, title: "team", empty: "No members.",
		opens: []OpenKey{{Key: "T"}},
		help: []HelpRow{
			{"More", "T", "team: members, add (name and public key), remove"},
		},
		load: func(m *Model) (listResult, error) {
			res := listResult{head: []string{"NAME", "PUBLIC KEY", ""}}
			me := m.app.WS.PublicKey()
			res.info = []string{
				dimStyle.Render("you: ") + m.app.Actor() + dimStyle.Render("  workspace: ") + m.app.WS.Config.Name + " (" + m.shortPaths(m.app.WS.Dir) + ")",
				dimStyle.Render("your public key (send it to a teammate so they can add you): ") + m.app.WS.PublicKey(),
				"",
			}
			for _, r := range m.app.TeamList() {
				you := ""
				if r.Key == me {
					you = "(you)"
				}
				res.rows = append(res.rows, []string{r.Name, r.Key, you})
				res.data = append(res.data, r.Name)
			}
			return res, nil
		},
		actions: []listAction{
			{key: "a", label: "add", global: true, run: func(m *Model, _ any) tea.Cmd { m.teamAddForm(); return nil }},
			{key: "x", label: "remove", run: teamRemoveModal},
		},
	}, "Team: members and my public key", "Team")
	registerAction(Action{Name: "Team: add a member", Group: "Team", Key: "T, a", Run: func(m *Model) tea.Cmd {
		m.screen = scrTeam
		m.teamAddForm()
		return m.open(scrTeam)
	}})
}
