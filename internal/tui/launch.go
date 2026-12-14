package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// Launch: the form version of `agentctl launch`. It collects the options,
// checks the things that need another screen first (a missing provider key,
// the network listener for Docker, the warning for full access), then calls
// app.Launch, the same function the command uses, and opens the new agent.
//
// scrLaunch is a registered screen whose only job is to open the form; the
// form itself is the shared modal form, so the first-run checklist, key L and
// tests all reach it the same way.
const scrLaunch screen = "launch"

const (
	lfKind = iota
	lfName
	lfAccess
	lfRuntime
	lfWorkdir
	lfProvider
	lfModel
	lfTask
	lfRoles
)

// launchRun connects the app.Launch goroutine (which asks to confirm each
// role's plan) with the UI.
type launchRun struct {
	asks chan launchAsk
	done chan launchResult
}

type launchAsk struct {
	role  string
	plan  []module.Change
	reply chan bool
}

type launchResult struct {
	ag  *model.Agent
	err error
}

type (
	launchAskMsg struct {
		run *launchRun
		f   *form
		ask launchAsk
	}
	launchDoneMsg struct {
		f    *form
		name string
		res  launchResult
	}
)

func waitLaunch(run *launchRun, f *form, name string) tea.Cmd {
	return func() tea.Msg {
		select {
		case a := <-run.asks:
			return launchAskMsg{run, f, a}
		case r := <-run.done:
			return launchDoneMsg{f, name, r}
		}
	}
}

func realChanges(ch []module.Change) bool {
	for _, c := range ch {
		if c.Op != "noop" && c.Op != "keep" {
			return true
		}
	}
	return false
}

type launchScreen struct{}

func (launchScreen) ID() screen          { return scrLaunch }
func (launchScreen) Title(*Model) string { return "launch" }
func (launchScreen) Keys() []OpenKey     { return []OpenKey{{Key: "L"}} }
func (launchScreen) Help() []HelpRow {
	return []HelpRow{{"Agents", "L", "launch a managed agent (Claude Code, Codex, BYOK) and start it"}}
}

// Init opens the form on top of the agents screen.
func (launchScreen) Init(m *Model) tea.Cmd {
	m.screen = scrAgents
	m.launchForm()
	return nil
}
func (launchScreen) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) { return m, nil }
func (launchScreen) View(m *Model) (string, string)                     { return "", "" }

func (launchScreen) Msg(m *Model, msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case launchAskMsg:
		m.askBind(msg)
		return nil, true
	case launchDoneMsg:
		return m.onLaunched(msg), true
	}
	return nil, false
}

func (m *Model) launchForm() {
	f := newForm("Launch an agent")
	f.intro = []string{"Creates an agent that agentctl runs and supervises, binds the roles and starts it."}
	f.addChoice("kind", "claude-code and codex run those CLIs (they use your login unless a key is stored); byok runs agentctl's own loop against an LLM API",
		model.KindClaudeCode, model.KindCodex, model.KindBYOK)
	f.add("name", "reviewer", "letters, digits, - and _", true)
	acc := f.addChoice("access", "", model.AccessEdit, model.AccessRead, model.AccessFull)
	acc.hintFn = func(fl *field) string {
		switch fl.choices[fl.choice] {
		case model.AccessRead:
			return "read: the agent can look at files but not change anything"
		case model.AccessFull:
			return "WARNING full: no tool restrictions, the agent can run anything as your user"
		}
		return "edit: the agent may change files in its working folder (default)"
	}
	f.addChoice("runtime", "local runs on this machine; docker runs in a container and needs the network listener (Settings, Network)", "local", "docker")
	f.add("workdir", "~/code/app", "folder the agent works in; ~ is expanded. Empty: a private folder", false)
	prov := f.addChoice("provider", "byok only (anthropic by default): whose API key to use", model.Providers...)
	mdl := f.add("model", agentrun.DefaultAnthropicModel, "byok only: required for openai and openrouter; anthropic defaults to "+agentrun.DefaultAnthropicModel, false)
	prov.onChange = func() {
		if prov.choices[prov.choice] == model.ProviderAnthropic {
			mdl.in.Placeholder = agentrun.DefaultAnthropicModel
		} else {
			mdl.in.Placeholder = "required for " + prov.choices[prov.choice]
		}
	}
	f.add("task", "", "optional first instruction, run once when the agent first starts", false)
	var roles []string
	if m.st != nil {
		for _, r := range m.st.Roles {
			roles = append(roles, r.Name)
		}
	}
	f.addMulti("roles", "cloud roles to bind before it starts (each shows its plan first); none is fine", roles...)
	f.submit = func() tea.Cmd { return m.submitLaunch(f) }
	m.form = f
}

func (m *Model) submitLaunch(f *form) tea.Cmd {
	kind, rt, name := f.value(lfKind), f.value(lfRuntime), f.value(lfName)
	if err := model.ValidName(name); err != nil {
		f.err = err.Error()
		return f.setFocus(lfName)
	}
	spec := model.ManagedSpec{Access: f.value(lfAccess), Model: f.value(lfModel), Task: f.value(lfTask)}
	if kind == model.KindBYOK {
		spec.Provider = f.value(lfProvider)
		if spec.Model == "" && spec.Provider != model.ProviderAnthropic {
			f.err = "model is required for " + spec.Provider
			return f.setFocus(lfModel)
		}
	}
	workdir, err := app.ExpandWorkdir(f.value(lfWorkdir))
	if err != nil {
		f.err = err.Error()
		return f.setFocus(lfWorkdir)
	}
	var roles []string
	if v := f.value(lfRoles); v != "" {
		roles = strings.Split(v, ",")
	}
	opts := app.LaunchOpts{Name: name, Kind: kind, Runtime: rt, Workdir: workdir, Roles: roles, Spec: spec}

	if rt == "docker" && m.app.WS.LiveControl().Listen == "" {
		m.modal = &modal{
			title: "Docker agents need the network listener",
			body:  []string{"The supervisor in the container reaches serve over TLS.", "Turn the listener on in Settings, then launch again."},
			opts: []option{
				{"o", "open Network settings", func() tea.Cmd { m.form = nil; return m.open(scrSetNetwork) }},
				{"c", "cancel", nil},
			},
		}
		return nil
	}
	proceed := func() tea.Cmd { return m.launchKey(f, opts) }
	if spec.Access == model.AccessFull && f.confirmed != f.signature() {
		m.modal = &modal{
			title: "Full access",
			body:  []string{errStyle.Render("This agent gets no tool restrictions."), "It can run any command as your user, inside its folder or not."},
			opts: []option{
				{"y", "launch with full access", func() tea.Cmd { f.confirmed = f.signature(); return proceed() }},
				{"n", "go back", nil},
			},
			cursor: 1,
		}
		return nil
	}
	return proceed()
}

// launchKey asks for the provider key when the agent needs one and none is
// stored, in a masked field, then carries on.
func (m *Model) launchKey(f *form, o app.LaunchOpts) tea.Cmd {
	provider := o.Spec.Provider
	if provider == "" {
		provider = model.ProviderForKind(o.Kind)
	}
	need := o.Kind == model.KindBYOK || o.Runtime == "docker"
	if need && provider != "" && m.st != nil {
		for _, p := range app.ProviderKeysIn(m.st) {
			if p.Name == provider && !p.Set {
				m.setKeyForm(provider, func(m *Model) tea.Cmd {
					// Back to the launch form with the key in place, and go on.
					if st, err := m.app.Load(); err == nil {
						m.st = st // the new key, before the next loadCmd answers
					}
					m.form = f
					return f.trySubmit()
				})
				m.form.intro = append([]string{"The " + provider + " key is not set yet; the agent needs it to start."}, m.form.intro...)
				return nil
			}
		}
	}
	return m.runLaunch(f, o)
}

func (m *Model) runLaunch(f *form, o app.LaunchOpts) tea.Cmd {
	run := &launchRun{asks: make(chan launchAsk), done: make(chan launchResult, 1)}
	o.ConfirmBind = func(role string, plan []module.Change) (bool, error) {
		if !realChanges(plan) {
			return true, nil
		}
		a := launchAsk{role, plan, make(chan bool, 1)}
		run.asks <- a
		return <-a.reply, nil
	}
	f.busy = true
	a, name := m.app, o.Name
	go func() {
		ag, err := a.Launch(o)
		run.done <- launchResult{ag, err}
	}()
	return tea.Batch(waitLaunch(run, f, name), m.startBusy("launching "+name+"…", nil))
}

func (m *Model) askBind(msg launchAskMsg) {
	md := &modal{title: fmt.Sprintf("Bind %s to %s", msg.f.value(lfName), msg.ask.role)}
	md.body = append([]string{"Plan:"}, planLines(msg.ask.plan)...)
	md.body = append(md.body, "", "Apply these changes?")
	answer := func(ok bool) func() tea.Cmd {
		return func() tea.Cmd {
			msg.ask.reply <- ok
			return waitLaunch(msg.run, msg.f, msg.f.value(lfName))
		}
	}
	md.opts = []option{{"y", "apply", answer(true)}, {"n", "cancel", answer(false)}}
	md.cursor = 1
	md.cancel = answer(false)
	m.modal = md
}

func (m *Model) onLaunched(msg launchDoneMsg) tea.Cmd {
	m.busy = ""
	// The agent may exist even when a later step failed: show the state as is.
	if st, err := m.app.Load(); err == nil {
		m.st = st
	}
	if msg.res.err != nil {
		if m.form == msg.f {
			msg.f.busy = false
			msg.f.err = msg.res.err.Error()
			return loadCmd(m.app)
		}
		m.setFlash(false, "%v", msg.res.err)
		return loadCmd(m.app)
	}
	if m.form == msg.f {
		m.form = nil
	}
	m.setFlash(true, "Launched %s. Press c in its screen to chat.", msg.name)
	return tea.Batch(loadCmd(m.app), m.openDetail(msg.res.ag.ID))
}

func init() {
	register(launchScreen{})
}
