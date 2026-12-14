package tui

import (
	"encoding/json"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// Network listener: control.listen, TLS hosts and bring-your-own
// certificate paths (per machine, .agentctl/control.json) and the CA
// fingerprint remote clients pin. serve binds the port when it starts, so a
// change needs a restart; the screen offers to restart the built-in serve.
type setNetworkState struct{ info app.NetworkInfo }

func netState(m *Model) *setNetworkState {
	return stateOf(m, scrSetNetwork, func() *setNetworkState { return &setNetworkState{} })
}

type settingsNetwork struct{}

func (settingsNetwork) ID() screen          { return scrSetNetwork }
func (settingsNetwork) Title(*Model) string { return "settings › network" }
func (settingsNetwork) Init(m *Model) tea.Cmd {
	netState(m).info = m.app.Network()
	return nil
}
func (settingsNetwork) Keys() []OpenKey { return nil }
func (settingsNetwork) Help() []HelpRow {
	return []HelpRow{{"Settings", "e / enter", "edit the listener (serve must restart to apply)"}}
}

func (settingsNetwork) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		return m, m.open(scrSettings)
	case "e", "enter":
		m.networkForm()
	}
	return m, nil
}

func (m *Model) networkForm() {
	in := netState(m).info
	f := newForm("Network listener")
	f.intro = []string{"Per machine (.agentctl/control.json). Needed for Docker and remote agents."}
	keys := []string{"listen", "tls_hosts", "tls_cert", "tls_key", "tls_ca"}
	cur := []string{in.Listen, strings.Join(in.TLSHosts, ", "), in.TLSCert, in.TLSKey, in.TLSCA}
	f.add("listen", ":7443", "address serve listens on, e.g. :7443 or 0.0.0.0:7443; empty turns the listener off", false).in.SetValue(cur[0])
	f.add("tls hosts", "build.example.com, 10.0.0.5", "extra names for the generated server certificate, comma separated", false).in.SetValue(cur[1])
	f.add("cert", "", "bring your own certificate (PEM path); empty uses the generated one", false).in.SetValue(cur[2])
	f.add("key", "", "private key file of your certificate (a path, not the key)", false).in.SetValue(cur[3])
	f.add("ca", "", "CA that signed your certificate (needed with a cert); pinned by clients", false).in.SetValue(cur[4])
	f.submit = func() tea.Cmd {
		type change struct{ key, val string }
		var changes []change
		for i, k := range keys {
			v := f.value(i)
			if v == cur[i] {
				continue
			}
			if k == "tls_hosts" && v != "" {
				var hosts []string
				for _, h := range strings.Split(v, ",") {
					if h = strings.TrimSpace(h); h != "" {
						hosts = append(hosts, h)
					}
				}
				b, _ := json.Marshal(hosts)
				v = string(b)
			}
			changes = append(changes, change{"control." + k, v})
		}
		if len(changes) == 0 {
			f.err = "nothing changed"
			return nil
		}
		return m.saveCmd(f, "saving the listener…", "Saved the listener settings.", func() error {
			for _, c := range changes {
				if _, err := m.app.ConfigSet(c.key, c.val); err != nil {
					return err
				}
			}
			return nil
		}, func(m *Model) tea.Cmd {
			netState(m).info = m.app.Network()
			return m.offerServeRestart()
		})
	}
	m.form = f
}

// offerServeRestart asks to restart the built-in serve after a listener
// change; a separate `agentctl serve` has to be restarted by hand.
func (m *Model) offerServeRestart() tea.Cmd {
	if !m.app.HasBuiltinServe() {
		if m.serveSt.Mode == "running" {
			m.setFlash(true, "Saved. Restart `agentctl serve` for the change to apply.")
		}
		return nil
	}
	m.modal = &modal{
		title: "Restart the built-in serve?",
		body:  []string{"serve binds the listener when it starts, so the change applies after a restart.", "Chat with running agents drops for a moment."},
		opts: []option{
			{"y", "restart now", func() tea.Cmd {
				return m.startBusy("restarting serve…", func() tea.Msg {
					_, err := m.app.RestartBuiltinServe(tuiLogf)
					return serveRestartMsg{err}
				})
			}},
			{"n", "later", nil},
		},
	}
	return nil
}

type serveRestartMsg struct{ err error }

func (settingsNetwork) Msg(m *Model, msg tea.Msg) (tea.Cmd, bool) {
	r, ok := msg.(serveRestartMsg)
	if !ok {
		return nil, false
	}
	m.busy = ""
	if r.err != nil {
		m.setFlash(false, "serve did not restart: %v", m.shortPaths(r.err.Error()))
	} else {
		m.setFlash(true, "Serve restarted with the new listener settings.")
	}
	netState(m).info = m.app.Network()
	return func() tea.Msg { return serveMsg{st: m.app.ServeState()} }, true
}

func (settingsNetwork) View(m *Model) (string, string) {
	in := netState(m).info
	var b strings.Builder
	b.WriteString(titleStyle.Render("Network listener") + "\n")
	b.WriteString(dimStyle.Render("Lets Docker and remote agents reach serve over TLS. Off by default.") + "\n\n")
	row := func(k, v string) {
		if v == "" {
			v = dimStyle.Render("-")
		}
		b.WriteString("  " + pad(k, 12) + v + "\n")
	}
	if in.Listen == "" {
		row("listen", dimStyle.Render("off"))
	} else {
		row("listen", in.Listen)
	}
	row("tls hosts", strings.Join(in.TLSHosts, ", "))
	row("cert", in.TLSCert)
	row("key", in.TLSKey)
	row("ca", in.TLSCA)
	b.WriteString("\n")
	switch {
	case in.Listen == "":
		b.WriteString(dimStyle.Render("  Press e and set a listen address such as :7443 to turn it on.") + "\n")
	case in.Fingerprint != "":
		b.WriteString("  CA fingerprint (remote machines pin this):\n  " + in.Fingerprint + "\n")
	default:
		b.WriteString(dimStyle.Render("  The CA fingerprint appears once serve has started with the listener.") + "\n")
	}
	b.WriteString("\n" + dimStyle.Render("  serve binds the port at start: a change needs a serve restart.") + "\n")
	return b.String(), hints("e", "edit", "esc", "back", "?", "help", "q", "agents")
}

func init() { register(settingsNetwork{}) }
