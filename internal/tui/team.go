package tui

import (
	"filippo.io/age"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/workspace"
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
		if _, err := age.ParseX25519Recipient(key); err != nil {
			f.err = "not an age public key: " + err.Error()
			return nil
		}
		f.busy = true
		return m.startBusy("adding "+name+"…", func() tea.Msg {
			err := m.app.TeamAdd(name, key)
			return formDoneMsg{f: f, id: id, text: "Added " + name + ". Commit agentctl.yaml and state.age so they can pull it.", err: err}
		})
	}
	m.form = f
}

// teamRemove removes a member. Removing yourself needs its own, explicit
// confirmation (type your name): you lose access to the state at once.
func teamRemoveModal(m *Model, d any) tea.Cmd {
	r := d.(workspace.Recipient)
	if m.app.IsSelf(r) {
		if len(m.app.TeamList()) < 2 {
			m.setFlash(false, "you are the last member: add someone else first, or the state could never be read again")
			return nil
		}
		m.teamSelfRemoveForm(r.Name)
		return nil
	}
	m.confirmModal("Remove "+r.Name+"?", []string{
		"The state is re-encrypted without them. They can still read old copies",
		"from git history, so rotate any secrets they could see.",
	}, "remove", func() tea.Cmd { return m.teamRemove(r.Name) })
	return nil
}

func (m *Model) teamRemove(name string) tea.Cmd {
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
}

func (m *Model) teamSelfRemoveForm(name string) {
	f := newForm("Remove YOURSELF from the team?")
	f.intro = []string{
		"This is you (" + name + "). The state is re-encrypted without your key:",
		"you will NOT be able to open this workspace afterwards, unless a teammate adds you again.",
		"Type your name to confirm, or esc to cancel.",
	}
	f.add("your name", name, "must match exactly: "+name, true)
	f.submit = func() tea.Cmd {
		if f.value(0) != name {
			f.err = "that is not your name (" + name + "): nothing was removed"
			return nil
		}
		m.form = nil
		return m.teamRemove(name)
	}
	m.form = f
}

func init() {
	registerList(&listScreen{
		id: scrTeam, title: "team", empty: "Just you so far", emptySub: "Add a teammate with their public key (n); they send it to you from their Team screen.", emptyKey: "n", emptyLabel: "add member",
		opens: []OpenKey{{Key: "T"}},
		help: []HelpRow{
			{"More", "T", "team: members; n adds one (name and public key), d removes"},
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
				res.data = append(res.data, r)
			}
			return res, nil
		},
		actions: []listAction{
			{key: "n", label: "add member", global: true, run: func(m *Model, _ any) tea.Cmd { m.teamAddForm(); return nil }},
			{key: "d", label: "remove", run: teamRemoveModal},
		},
	}, "Team: members and my public key", "Team")
	registerAction(Action{Name: "Team: add a member", Group: "Team", Key: "T, n", Run: func(m *Model) tea.Cmd {
		m.screen = scrTeam
		m.teamAddForm()
		return m.open(scrTeam)
	}})
}
