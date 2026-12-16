package tui

import (
	tea "github.com/charmbracelet/bubbletea"
)

// Secrets: names kept in the encrypted state (agentctl secret list/set/remove).
// Values are typed into a masked field, never shown again, never logged.

const scrSecrets screen = "secrets"

func (m *Model) secretSetForm(name string) {
	f := newForm("Set a secret")
	f.intro = []string{"GitHub App keys, PATs and the like. The value is hidden and cannot be shown again."}
	nf := f.add("name", "github-app-key", "LLM provider keys are set on the providers screen, not here", true)
	if name != "" {
		nf.in.SetValue(name)
	}
	f.addSecret("value", "paste it; nothing is echoed. For a multi-line key use `agentctl secret set NAME < file`", true)
	f.submit = func() tea.Cmd {
		n, v := f.value(0), f.fields[1].in.Value()
		f.busy = true
		return m.startBusy("storing "+n+"…", func() tea.Msg {
			rotated, err := m.app.SetSecret(n, v)
			text := "Stored secret " + n + "."
			if rotated {
				text = "Replaced secret " + n + "."
			}
			return formDoneMsg{f: f, id: scrSecrets, text: text, err: err}
		})
	}
	m.form = f
}

func init() {
	registerList(&listScreen{
		id: scrSecrets, title: "secrets", empty: "No secrets yet", emptySub: "Secrets (tokens, keys) are stored encrypted and only handed to agents by name. Press n to add one.", emptyKey: "n", emptyLabel: "new secret",
		opens: []OpenKey{{Key: "K"}},
		help: []HelpRow{
			{"More", "K", "secrets: names only; n adds, s replaces (masked input), d deletes"},
		},
		load: func(m *Model) (listResult, error) {
			names, err := m.app.SecretNames()
			res := listResult{head: []string{"NAME", "VALUE"}}
			for _, n := range names {
				res.rows = append(res.rows, []string{n, "set"})
				res.data = append(res.data, n)
			}
			return res, err
		},
		actions: []listAction{
			{key: "s", label: "set / replace", run: func(m *Model, d any) tea.Cmd { m.secretSetForm(d.(string)); return nil }},
			{key: "n", label: "new secret", global: true, run: func(m *Model, _ any) tea.Cmd { m.secretSetForm(""); return nil }},
			{key: "d", label: "delete", run: func(m *Model, d any) tea.Cmd {
				name := d.(string)
				m.confirmModal("Delete secret "+name+"?", []string{"Anything that uses it (a role's key, a PAT) stops working."}, "delete secret "+name, func() tea.Cmd {
					return m.listOp(scrSecrets, "deleting "+name+"…", "Deleted secret "+name+".", func() error { return m.app.RemoveSecret(name) })
				})
				return nil
			}},
		},
	}, "Secrets: list, set, remove", "Secrets")
	registerAction(Action{Name: "Secrets: set a secret", Group: "Secrets", Key: "K, n", Run: func(m *Model) tea.Cmd {
		cmd := m.open(scrSecrets)
		m.secretSetForm("")
		return cmd
	}})
}
