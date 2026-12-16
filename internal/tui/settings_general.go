package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// General settings: the keys of agentctl.yaml people change most.
type generalKey struct{ key, label string }

var generalKeys = []generalKey{
	{"runtime.default", "runtime"}, {"runtime.docker_image", "docker image"}, {"runtime.container_user", "container user"},
	{"clock_in.interval", "clock-in interval"}, {"clock_in.token_grace", "token grace"}, {"tui.serve", "tui serve"}, {"tui.animations", "animations"},
}

func animationsText(t workspace.TUIConfig) string {
	if t.AnimationsOn() {
		return "on"
	}
	return "off"
}

func generalValues(m *Model) []string {
	c := m.app.WS.Config
	rt := c.Runtime.Default
	if rt == "" {
		rt = "local"
	}
	return []string{rt, c.Runtime.DockerImage, c.Runtime.ContainerUser, c.ClockIn.IntervalDuration().String(), c.ClockIn.GraceDuration().String(), c.TUI.ServePolicy(), animationsText(c.TUI)}
}

type settingsGeneral struct{}

func (settingsGeneral) ID() screen          { return scrSetGeneral }
func (settingsGeneral) Title(*Model) string { return "settings › general" }
func (settingsGeneral) Init(*Model) tea.Cmd { return nil }
func (settingsGeneral) Keys() []OpenKey     { return nil }
func (settingsGeneral) Help() []HelpRow {
	return []HelpRow{{"Settings", "e / enter", "edit general settings"}}
}

func (settingsGeneral) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		return m, m.open(scrSettings)
	case "e", "enter":
		m.generalForm()
	}
	return m, nil
}

func (m *Model) generalForm() {
	cur := generalValues(m)
	f := newForm("General settings")
	f.intro = []string{"Written to agentctl.yaml, like `agentctl config set`."}
	f.addChoice("runtime", "where new agents run by default", "local", "docker", "none", "remote").setChoice(cur[0])
	f.add("docker image", "node:22", "image for docker agents when none is given", false).in.SetValue(cur[1])
	f.add("container user", "1000:1000", "UID[:GID] docker agents run as (empty: you, or a non-root user)", false).in.SetValue(cur[2])
	f.add("clock-in interval", "30s", "how often agents are expected to clock in, e.g. 30s or 1m", false).in.SetValue(cur[3])
	f.add("token grace", "10m", "how long a rotated-out control token still works, e.g. 10m", false).in.SetValue(cur[4])
	f.addChoice("tui serve", "auto: start serve in the TUI; off: never; background: keep it running after you quit", workspace.ServeAuto, workspace.ServeOff, workspace.ServeBackground).setChoice(cur[5])
	f.addChoice("animations", "fades and slides in the TUI (AGENTCTL_NO_ANIMATION=1 also turns them off)", "on", "off").setChoice(cur[6])
	f.submit = func() tea.Cmd {
		type change struct{ key, val string }
		var changes []change
		for i, g := range generalKeys {
			if v := f.value(i); v != cur[i] {
				changes = append(changes, change{g.key, v})
			}
		}
		if len(changes) == 0 {
			f.err = "nothing changed"
			return nil
		}
		return m.saveCmd(f, "saving…", "Saved general settings.", func() error {
			for _, c := range changes {
				if _, err := m.app.ConfigSet(c.key, c.val); err != nil {
					return err
				}
			}
			return nil
		}, nil)
	}
	m.form = f
}

func (settingsGeneral) View(m *Model) (string, string) {
	var b strings.Builder
	for i, v := range generalValues(m) {
		if v == "" {
			v = faintStyle.Render("-")
		}
		b.WriteString(dimStyle.Render(pad(generalKeys[i].label, 20)) + v + "\n")
	}
	return b.String(), hints("e", "edit", "esc", "back")
}

func init() { register(settingsGeneral{}) }
