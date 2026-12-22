package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// Settings: a menu of sections, each its own screen and file.
//
//	settings           this menu (key S on the agents screen)
//	settings-modules   settings_modules.go    connect AWS, GCP, GitHub, Kubernetes, plugins
//	settings-providers settings_providers.go  LLM provider API keys
//	settings-network   settings_network.go    the TLS listener of serve
//	settings-general   settings_general.go    runtime, clock-in and serve defaults
//	settings-alerts    settings_alerts.go     alert defaults and webhooks
//
// Logic is in internal/app (ConfigSet, SetModuleSetting, CheckModule,
// SetProviderKey, Network); the screens only collect input and show results.
const (
	scrSettings     screen = "settings"
	scrSetModules   screen = "settings-modules"
	scrSetProviders screen = "settings-providers"
	scrSetNetwork   screen = "settings-network"
	scrSetGeneral   screen = "settings-general"
)

// scrSetAlerts (settings_alerts.go) is the Alerts section.

type settingsState struct{ cursor int }

func setState(m *Model) *settingsState {
	return stateOf(m, scrSettings, func() *settingsState { return &settingsState{} })
}

type settingsSection struct {
	id    screen
	name  string
	about func(m *Model) string
}

func settingsSections() []settingsSection {
	return []settingsSection{
		{scrSetModules, "Modules", func(m *Model) string {
			return fmt.Sprintf("AWS, GCP, GitHub, Kubernetes and plugins: where agents get permissions (%d configured)", len(m.app.WS.Config.Modules))
		}},
		{scrSetProviders, "Provider API keys", func(m *Model) string {
			if m.st == nil {
				return "anthropic, openai, openrouter"
			}
			set := 0
			for _, p := range providerRows(m) {
				if p.Set {
					set++
				}
			}
			return fmt.Sprintf("keys for managed Claude Code, Codex and BYOK agents (%d of 3 set)", set)
		}},
		{scrSetNetwork, "Network listener", func(m *Model) string {
			if n := m.app.Network(); n.Listen != "" {
				return "serve listens on " + n.Listen + " (Docker and remote agents)"
			}
			return "off: needed for Docker and remote agents"
		}},
		{scrSetGeneral, "General", func(m *Model) string {
			return "default runtime, Docker image, clock-in timing, serve behaviour"
		}},
		{scrSetAlerts, "Alerts", func(m *Model) string {
			n := len(m.hooks)
			return fmt.Sprintf("where each level of a scheduled run goes: chat and the list mark, webhooks (%s)", plural(n, "webhook", "webhooks"))
		}},
	}
}

type settingsMenu struct{}

func (settingsMenu) ID() screen            { return scrSettings }
func (settingsMenu) Title(*Model) string   { return "settings" }
func (settingsMenu) Init(m *Model) tea.Cmd { return nil }
func (settingsMenu) Keys() []OpenKey       { return []OpenKey{{Key: "S"}} }
func (settingsMenu) Help() []HelpRow {
	return []HelpRow{
		{"Agents", "S", "settings: modules, API keys, network, general"},
		{"Settings", "↑/↓ enter", "pick a section"}, {"Settings", "esc", "back to the agents screen"},
	}
}

func (settingsMenu) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s, secs := setState(m), settingsSections()
	switch k.String() {
	case "up", "k":
		if s.cursor > 0 {
			s.cursor--
		}
	case "down", "j":
		if s.cursor < len(secs)-1 {
			s.cursor++
		}
	case "enter":
		return m, m.open(secs[s.cursor].id)
	case "esc":
		return m, m.open(scrAgents)
	}
	return m, nil
}

func (settingsMenu) View(m *Model) (string, string) {
	s := setState(m)
	var b strings.Builder
	b.WriteString(dimStyle.Render("Pick a section and press enter. Start with Modules (connect AWS, GCP, GitHub) and Providers (the AI key).") + "\n\n")
	var rows [][]string
	for _, sec := range settingsSections() {
		rows = append(rows, []string{sec.name, sec.about(m)})
	}
	off := 0
	b.WriteString(m.table(tableSpec{id: "settings", head: []string{"Section", "About"}, rows: rows, max: []int{24, 100}, sel: s.cursor, offset: &off, visible: max(1, m.bodyHeight()-2)}))
	return b.String(), hints("enter", "open", "esc", "back")
}

func init() { register(settingsMenu{}) }

// ---- shared by the sections ----

// settingsSavedMsg is the result of saving a settings form in the background.
type settingsSavedMsg struct {
	f    *form
	text string // flash on success
	err  error
	then func(m *Model) tea.Cmd // runs after a successful save (may be nil)
}

// saveCmd runs fn in the background for form f. On success the form closes,
// text is flashed and then (if any) runs; on failure the form stays open with
// the error under the title.
func (m *Model) saveCmd(f *form, busy, text string, fn func() error, then func(m *Model) tea.Cmd) tea.Cmd {
	f.busy = true
	return m.startBusy(busy, func() tea.Msg {
		return settingsSavedMsg{f: f, text: text, err: fn(), then: then}
	})
}

func (m *Model) onSettingsSaved(msg settingsSavedMsg) tea.Cmd {
	m.busy = ""
	if msg.err != nil {
		if m.form == msg.f {
			msg.f.busy = false
			msg.f.err = msg.err.Error()
		} else {
			m.setFlash(false, "%v", msg.err)
		}
		return nil
	}
	if m.form == msg.f {
		m.form = nil
	}
	m.setFlash(true, "%s", msg.text)
	cmds := []tea.Cmd{loadCmd(m.app)}
	if msg.then != nil {
		cmds = append(cmds, msg.then(m))
	}
	return tea.Batch(cmds...)
}

// settingsMsg lets one registered screen own the shared message types.
func (settingsMenu) Msg(m *Model, msg tea.Msg) (tea.Cmd, bool) {
	if s, ok := msg.(settingsSavedMsg); ok {
		return m.onSettingsSaved(s), true
	}
	return nil, false
}
