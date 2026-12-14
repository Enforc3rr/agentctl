package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// checkTimeout bounds the catalogue load of the permission check: a slow or
// unreachable cloud only skips the check, it never blocks saving a role.
// (Same as the CLI.)
var checkTimeout = 20 * time.Second

type (
	roleModulesMsg  struct{ infos []module.Info }
	agentCreatedMsg struct {
		f    *form
		name string
		err  error
	}
	roleCheckMsg struct {
		f       *form
		mod     string
		sig     string
		spec    map[string]any
		unknown []app.UnknownPermission
		err     error
	}
	roleCreatedMsg struct {
		f            *form
		name, module string
		warn         string
		err          error
	}
)

// selectCreated moves the cursor onto the agent or role that was just created.
func (m *Model) selectCreated() {
	if m.selectAgent != "" {
		m.filter.SetValue("")
		for i, a := range m.visibleAgents() {
			if a.Name == m.selectAgent {
				m.cursor, m.selectAgent = i, ""
				break
			}
		}
	}
	if m.selectRole != "" {
		for i, r := range m.st.Roles {
			if r.Name == m.selectRole {
				m.roles.cursor, m.selectRole = i, ""
				break
			}
		}
	}
}

// ---- new agent ----

func (m *Model) newAgentForm() {
	f := newForm("New agent")
	f.add("name", "reviewer", "letters, digits, - and _", true)
	f.addChoice("runtime", "default uses the runtime from agentctl.yaml; none runs elsewhere and only fetches credentials; remote runs on another machine and joins with a token (needs control.listen)",
		"default", "local", "docker", "none", "remote")
	f.add("command", "python3 indexer.py", "split on spaces, quotes keep words together; for anything fancier use `agentctl agent create`", false)
	f.add("image", "node:22", "container image, docker runtime only (empty: the default from agentctl.yaml)", false)
	f.add("workdir", "", "working directory for the command", false)
	f.add("kind", model.KindCustom, "claude-code, custom, process or any label", false)
	f.add("description", "", "", false)
	f.addChoice("managed", "no: you run the agent yourself; or let agentctl launch and supervise Claude Code, Codex or a BYOK agent (no command; the docker runtime also needs the control.listen setting, and an --image for claude-code and codex)",
		"no", model.KindClaudeCode, model.KindCodex, model.KindBYOK)
	f.addChoice("access", "managed only: the agent's own tools. read: read-only; edit: may change files; full: no restrictions",
		model.AccessEdit, model.AccessRead, model.AccessFull)
	f.addChoice("provider", "managed byok only: whose API key to use (set it with `agentctl provider set`)",
		append([]string{"none"}, model.Providers...)...)
	f.add("model", "", "managed only: model name (byok: required, except anthropic which defaults to claude-opus-5-5)", false)
	f.add("task", "", "managed only: first instruction, run once when the agent first starts", false)
	f.submit = func() tea.Cmd { return m.submitAgent(f) }
	m.form = f
}

func (m *Model) submitAgent(f *form) tea.Cmd {
	command, err := splitCommand(f.value(2))
	if err != nil {
		f.err = err.Error()
		return f.setFocus(2)
	}
	rt := f.value(1)
	if rt == "default" {
		rt = ""
	}
	o := app.CreateAgentOpts{
		Name: f.value(0), Kind: f.value(5), Description: f.value(6),
		Runtime: model.Runtime{Type: rt, Image: f.value(3), Command: command, Workdir: f.value(4)},
	}
	if mk := f.value(7); mk != "no" {
		prov := f.value(9)
		if prov == "none" {
			prov = ""
		}
		o.Kind = mk
		o.Managed = &model.ManagedSpec{Access: f.value(8), Provider: prov, Model: f.value(10), Task: f.value(11)}
	}
	f.busy = true
	return m.startBusy("creating "+o.Name+"…", func() tea.Msg {
		_, err := m.app.CreateAgent(o)
		return agentCreatedMsg{f, o.Name, err}
	})
}

func (m *Model) onAgentCreated(msg agentCreatedMsg) (tea.Model, tea.Cmd) {
	m.busy = ""
	if msg.err != nil && m.form == msg.f {
		msg.f.busy = false
		msg.f.err = msg.err.Error()
		return m, nil
	}
	if msg.err != nil {
		m.setFlash(false, "%v", msg.err)
		return m, nil
	}
	if m.form == msg.f {
		// Still on the form (opened from the agents screen): select the new agent.
		m.form = nil
		m.selectAgent = msg.name
	}
	m.setFlash(true, "Created agent %s. Press enter, then b to bind a role.", msg.name)
	return m, loadCmd(m.app)
}

// ---- new role ----

// roleModulesCmd lists the modules a role can be created for: the ones the
// catalogue shows, minus workspace plugins this machine has not trusted.
func roleModulesCmd(a *app.App) tea.Cmd {
	return func() tea.Msg {
		var infos []module.Info
		for _, mod := range a.Modules() {
			if !app.IsUntrusted(mod) {
				infos = append(infos, mod.Info())
			}
		}
		return roleModulesMsg{infos}
	}
}

func (m *Model) onRoleModules(msg roleModulesMsg) (tea.Model, tea.Cmd) {
	m.clearBusy("loading modules…")
	if m.screen != scrRoles || m.modal != nil || m.form != nil {
		return m, nil // left the roles screen or opened something else meanwhile
	}
	if len(msg.infos) == 0 {
		m.setFlash(false, "no modules available")
		return m, nil
	}
	md := &modal{title: "New role: which module?", list: true}
	for i, in := range msg.infos {
		key := ""
		if i < 9 {
			key = fmt.Sprint(i + 1)
		}
		label := in.Name
		if in.External {
			label += " (plugin)"
		}
		if in.Description != "" {
			label += "  " + in.Description
		}
		md.opts = append(md.opts, option{key, label, func() tea.Cmd {
			m.newRoleForm(in)
			return nil
		}})
	}
	m.modal = md
	return m, nil
}

func (m *Model) newRoleForm(in module.Info) {
	f := newForm("New " + in.Name + " role")
	f.intro = []string{"Values are read as YAML: [a, b] is a list, 5 a number. Empty fields are left out."}
	f.add("name", "s3-reader", "letters, digits, - and _", true)
	f.add("description", "", "what the role is for", false)
	for _, sf := range in.RoleSpec {
		hint := sf.Type
		if sf.Required {
			hint += " (required)"
		}
		if sf.Description != "" {
			hint += ": " + sf.Description
		}
		f.add(sf.Name, sf.Example, hint, sf.Required)
	}
	f.submit = func() tea.Cmd { return m.submitRole(f, in) }
	m.form = f
}

// roleSpec builds the spec like `--set` does: non-empty values parse as YAML.
func roleSpec(f *form, in module.Info) map[string]any {
	spec := map[string]any{}
	for i, sf := range in.RoleSpec {
		if v := f.value(i + 2); v != "" {
			spec[sf.Name] = app.ParseSpecValue(v)
		}
	}
	return app.NormalizeSpec(spec).(map[string]any)
}

func (m *Model) submitRole(f *form, in module.Info) tea.Cmd {
	spec := roleSpec(f, in)
	sig := f.signature()
	f.busy = true
	// Warned about these values already: the second ctrl+s saves anyway.
	if f.confirmed == sig {
		return m.startBusy("creating "+f.value(0)+"…", m.createRoleCmd(f, in.Name, spec, ""))
	}
	a := m.app
	return m.startBusy("checking permissions…", func() tea.Msg {
		type result struct {
			unknown []app.UnknownPermission
			err     error
		}
		done := make(chan result, 1)
		go func() {
			u, err := a.CheckPermissions(in.Name, spec)
			done <- result{u, err}
		}()
		select {
		case r := <-done:
			return roleCheckMsg{f, in.Name, sig, spec, r.unknown, r.err}
		case <-time.After(checkTimeout):
			return roleCheckMsg{f, in.Name, sig, spec, nil, fmt.Errorf("timed out after %s", checkTimeout)}
		}
	})
}

func (m *Model) createRoleCmd(f *form, mod string, spec map[string]any, warn string) tea.Cmd {
	name, desc := f.value(0), f.value(1)
	a := m.app
	return func() tea.Msg {
		_, err := a.CreateRole(name, mod, desc, spec)
		return roleCreatedMsg{f, name, mod, warn, err}
	}
}

func (m *Model) onRoleCheck(msg roleCheckMsg) (tea.Model, tea.Cmd) {
	if m.form != msg.f {
		m.clearBusy("checking permissions…") // closed while checking: nothing to do
		return m, nil
	}
	f := msg.f
	mod := msg.mod
	switch {
	case msg.err != nil:
		return m, m.startBusy("creating "+f.value(0)+"…",
			m.createRoleCmd(f, mod, msg.spec, "could not check permissions: "+msg.err.Error()))
	case len(msg.unknown) > 0:
		m.busy = ""
		f.busy = false
		var lines []string
		for _, u := range msg.unknown {
			lines = append(lines, u.Describe())
		}
		f.err = strings.Join(lines, "\n") + "\nFix them, or press ctrl+s again to save anyway."
		f.confirmed = msg.sig
		return m, nil
	}
	return m, m.startBusy("creating "+f.value(0)+"…", m.createRoleCmd(f, mod, msg.spec, ""))
}

func (m *Model) onRoleCreated(msg roleCreatedMsg) (tea.Model, tea.Cmd) {
	m.busy = ""
	if msg.err != nil {
		if m.form == msg.f {
			msg.f.busy = false
			msg.f.err = msg.err.Error()
		} else {
			m.setFlash(false, "%v", msg.err)
		}
		return m, nil
	}
	if m.form == msg.f {
		m.form = nil
		m.selectRole = msg.name
	}
	text := fmt.Sprintf("Created %s role %s. Bind it from an agent's detail screen with b.", msg.module, msg.name)
	if msg.warn != "" {
		text = fmt.Sprintf("Created %s role %s (warning: %s). Bind it from an agent's detail screen with b.", msg.module, msg.name, msg.warn)
	}
	m.setFlash(true, "%s", text)
	return m, loadCmd(m.app)
}

// clearBusy stops the spinner only if it is still showing text, so a late
// result doesn't hide the spinner of another operation.
func (m *Model) clearBusy(text string) {
	if m.busy == text {
		m.busy = ""
	}
}
