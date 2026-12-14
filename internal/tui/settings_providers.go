package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// Provider API keys: anthropic, openai, openrouter. The list shows only "set"
// or "not set" (plus when); a key is typed into a masked field, never echoed,
// never put in a message, the audit log or tui.log.
type setProvidersState struct{ cursor int }

func provState(m *Model) *setProvidersState {
	return stateOf(m, scrSetProviders, func() *setProvidersState { return &setProvidersState{} })
}

func providerRows(m *Model) []app.ProviderKeyStatus {
	if m.st == nil {
		return nil
	}
	return app.ProviderKeysIn(m.st)
}

// setKeyForm is a one-field form with a masked key field. onSaved runs after
// the key is stored.
func (m *Model) setKeyForm(provider string, onSaved func(m *Model) tea.Cmd) {
	f := newForm("API key for " + provider)
	f.intro = []string{"Stored encrypted in the workspace; shown only as set / not set afterwards."}
	f.addSecret("key", "paste the key; it is hidden. It goes only into the environment of the managed agent that needs it.", true)
	f.submit = func() tea.Cmd {
		key := f.fields[0].in.Value()
		return m.saveCmd(f, "storing the "+provider+" key…", "Stored the "+provider+" key.", func() error {
			_, err := m.app.SetProviderKey(provider, key)
			return err
		}, onSaved)
	}
	m.form = f
}

type settingsProviders struct{}

func (settingsProviders) ID() screen          { return scrSetProviders }
func (settingsProviders) Title(*Model) string { return "settings › API keys" }
func (settingsProviders) Init(m *Model) tea.Cmd {
	provState(m).cursor = 0
	return loadCmd(m.app)
}
func (settingsProviders) Keys() []OpenKey { return nil }
func (settingsProviders) Help() []HelpRow {
	return []HelpRow{{"Settings", "s / x", "set / remove the provider key under the cursor (masked field)"}}
}

func (settingsProviders) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s, rows := provState(m), providerRows(m)
	switch k.String() {
	case "up", "k":
		if s.cursor > 0 {
			s.cursor--
		}
	case "down", "j":
		if s.cursor < len(rows)-1 {
			s.cursor++
		}
	case "esc":
		return m, m.open(scrSettings)
	case "s", "enter":
		if s.cursor < len(rows) {
			m.setKeyForm(rows[s.cursor].Name, nil)
		}
	case "x":
		if s.cursor < len(rows) {
			m.removeKeyModal(rows[s.cursor])
		}
	}
	return m, nil
}

func (m *Model) removeKeyModal(p app.ProviderKeyStatus) {
	if !p.Set {
		m.setFlash(false, "no %s key is stored", p.Name)
		return
	}
	name := p.Name
	m.modal = &modal{
		title: "Remove the " + name + " key?",
		body:  []string{"Managed agents that need it cannot start until you set a key again."},
		opts: []option{
			{"y", "remove", func() tea.Cmd {
				return m.startBusy("removing the "+name+" key…", opCmd("Removed the "+name+" key.", func() error { return m.app.RemoveProviderKey(name) }))
			}},
			{"n", "cancel", nil},
		},
		cursor: 1,
	}
}

func (settingsProviders) View(m *Model) (string, string) {
	s := provState(m)
	var b strings.Builder
	b.WriteString(titleStyle.Render("Provider API keys") + "\n")
	b.WriteString(dimStyle.Render("Managed Claude Code uses the anthropic key, Codex the openai key, BYOK agents the one they name.") + "\n\n")
	rows := providerRows(m)
	if m.st == nil {
		b.WriteString(m.spin.View() + " loading…\n")
	}
	for i, p := range rows {
		cur := "  "
		if i == s.cursor {
			cur = selStyle.Render("▸ ")
		}
		state := warnStyle.Render("not set")
		if p.Set {
			state = okStyle.Render("set")
			if p.SetAt != nil {
				state += dimStyle.Render(" " + p.SetAt.Local().Format("2006-01-02 15:04"))
			}
		}
		b.WriteString(fmt.Sprintf("%s%s  %s\n", cur, pad(p.Name, 11), state))
	}
	return b.String(), hints("s", "set key", "x", "remove", "esc", "back", "?", "help", "q", "agents")
}

func init() { register(settingsProviders{}) }
