package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/images"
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
	lfName = iota
	lfAgent
	lfRuntime
	lfModel
	lfModules
	lfTask
)

const (
	runDocker = "Docker container (recommended)"
	runLocal  = "This machine"
	customAg  = "Custom program…"
)

// launchFunc is what the form calls to launch; tests swap it to see the options.
var launchFunc = func(a *app.App, o app.LaunchOpts) (*model.Agent, error) { return a.Launch(o) }

// launchRun connects the app.Launch goroutine (which asks to confirm each
// role's plan) with the UI.
type launchRun struct {
	name string // the agent being launched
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
	buildLineMsg struct {
		run  *buildRun
		f    *form
		line string
	}
	buildDoneMsg struct {
		f    *form
		kind string
		err  error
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
	return []HelpRow{{"Agents", "L", "launch an agent (same form as n): name, agent, where it runs, modules, instructions; then the roles for each module"}}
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
	case buildLineMsg:
		m.busy = "setting up the agent image: " + clip(msg.line, 70)
		return waitBuild(msg.run, msg.f, msg.run.kind), true
	case buildDoneMsg:
		m.busy = ""
		msg.f.busy = false
		if msg.err != nil {
			msg.f.err = msg.err.Error()
			return nil, true
		}
		m.setFlash(true, "The agent image is ready.")
		return msg.f.trySubmit(), true
	case launchAskMsg:
		m.askBind(msg)
		return nil, true
	case launchDoneMsg:
		return m.onLaunched(msg), true
	}
	return nil, false
}

// launchForm is step 1 of the new-agent wizard (keys n and L): name, which
// agent, where it runs, a model for the API agents, which modules it may use
// and optional instructions. Fields that do not apply are hidden. With modules
// chosen, enter goes to step 2 (permissions); otherwise it creates the agent.
// "Custom program…" hands over to the full form (newAgentForm).
func (m *Model) launchForm() {
	f := newForm("New agent")
	f.intro = []string{keyStyle.Render("Step 1 of 2  ● ○")}
	agents := app.LaunchAgents()
	labels := make([]string, 0, len(agents)+1)
	for _, ag := range agents {
		labels = append(labels, ag.Label)
	}
	labels = append(labels, customAg)
	var ag *field
	cur := func() (app.LaunchAgent, bool) { // false: the custom entry
		i := ag.choice
		if i < len(agents) {
			return agents[i], true
		}
		return app.LaunchAgent{}, false
	}
	custom := func() bool { _, ok := cur(); return !ok }

	nm := f.add("name", "", "letters, digits, - and _", true)
	nm.hidden = custom
	ag = f.addChoice("agent", "", labels...)
	ag.hintFn = func(*field) string {
		if a, ok := cur(); ok {
			return a.Hint
		}
		return "your own script or program: enter opens the full form (command, image, workdir, ...)"
	}

	rt := f.addChoice("runs in", "", runDocker, runLocal)
	rt.hidden = custom
	rt.hintFn = func(fl *field) string {
		a, _ := cur()
		if a.API() && m.app.DockerBYOKImage() == "" {
			return "This machine only: for a container, set runtime.docker_image first (Settings)"
		}
		if fl.choices[fl.choice] == runLocal {
			return "a process on this computer, in the agent's own folder"
		}
		if a.API() {
			return "isolated in Docker, in the image " + m.app.DockerBYOKImage() + " (setting runtime.docker_image)"
		}
		return "isolated in Docker; the image is picked for you (built here if missing)"
	}

	mdl := f.add("model", "", "", false)
	mdl.hidden = func() bool { a, ok := cur(); return !ok || !a.API() }
	mdl.hintFn = func(*field) string {
		a, _ := cur()
		return "the " + a.Provider + " model to use; the default is " + app.DefaultModel(a.Provider)
	}

	mods := m.app.LaunchModules()
	byName := map[string]app.ModuleChoice{}
	names := make([]string, 0, len(mods))
	display := map[string]string{}
	for _, mc := range mods {
		byName[mc.Name] = mc
		names = append(names, mc.Name)
		display[mc.Name] = mc.Label
	}
	mf := f.addMulti("modules", "", names...)
	mf.display = display
	mf.hidden = custom
	mf.dimmed = func(c string) bool { return !byName[c].Configured }
	mf.tag = func(c string) string {
		switch mc := byName[c]; {
		case !mc.Configured:
			return "not set up"
		case mc.Plugin:
			return "(plugin)"
		}
		return ""
	}
	mf.hintFn = func(fl *field) string {
		if len(fl.choices) == 0 {
			return "no modules available"
		}
		mc := byName[fl.choices[fl.choice]]
		switch {
		case !mc.Configured && mc.Found > 0:
			return mc.Label + " is not set up yet, but an account was found on this machine: space offers to open the module store"
		case !mc.Configured:
			return mc.Label + " is not set up yet: space offers to open its settings"
		case mc.Description != "":
			return mc.Description + ". Space ticks it; the next step picks its roles. None ticked: no cloud access."
		}
		return "space ticks a module; the next step picks the roles for each. None ticked: no cloud access."
	}
	mf.onToggle = func(i int) bool {
		mc := byName[mf.choices[i]]
		if mc.Configured {
			return true
		}
		m.modal = &modal{
			title: "The " + mc.Label + " module is not set up",
			body:  notSetUpBody(mc),
			opts: []option{
				{"s", "open Settings and leave", func() tea.Cmd { m.form = nil; return m.open(scrSettings) }},
				{"c", "stay here", nil},
			},
			cursor: 1,
		}
		return false
	}

	task := f.add("instructions", "e.g. Review open PRs in acme/api and list risks", "optional: what the agent should do first; run once when it first starts", false)
	task.hidden = custom

	ticked := func() []string {
		var l []string
		for _, n := range mf.pickedValues() {
			l = append(l, byName[n].Label)
		}
		return l
	}
	f.enterSubmits = true
	f.note = func() string {
		if custom() {
			return ""
		}
		if l := ticked(); len(l) > 0 {
			return "Next: choose roles for " + joinAnd(l)
		}
		return "No modules ticked: enter creates the agent now."
	}
	f.footerFn = func() string {
		enter := "create agent"
		if len(ticked()) > 0 {
			enter = "next: permissions"
		}
		if custom() {
			enter = "open the full form"
		}
		switch fl := f.fields[f.focus]; {
		case fl.multi:
			return hints("enter", enter, "space", "toggle", "←/→", "move", "tab", "next field", "esc", "cancel")
		case len(fl.choices) > 0:
			return hints("enter", enter, "←/→", "choose", "tab", "next field", "esc", "cancel")
		}
		return hints("enter", enter, "tab", "next field", "esc", "cancel")
	}

	auto := ""
	suggest := func() {
		a, ok := cur()
		if !ok {
			return
		}
		if v := strings.TrimSpace(nm.in.Value()); v == "" || v == auto {
			auto = app.SuggestAgentName(m.st, a.NameBase)
			nm.in.SetValue(auto)
		}
	}

	// The model is remembered per provider, so what was typed for one
	// provider is never submitted to another.
	typed := map[string]string{}
	prevProv := ""
	ag.onChange = func() {
		if prevProv != "" {
			typed[prevProv] = strings.TrimSpace(mdl.in.Value())
			prevProv = ""
		}
		a, ok := cur()
		if !ok {
			return
		}
		suggest()
		// Docker needs an image: API agents use runtime.docker_image.
		if a.API() && m.app.DockerBYOKImage() == "" {
			rt.choices, rt.choice = []string{runLocal}, 0
		} else if len(rt.choices) != 2 {
			rt.choices, rt.choice = []string{runDocker, runLocal}, 0
		}
		if a.API() {
			v := typed[a.Provider]
			if v == "" {
				v = app.DefaultModel(a.Provider)
			}
			mdl.in.SetValue(v)
			prevProv = a.Provider
		}
	}
	ag.onChange()
	f.submit = func() tea.Cmd { return m.submitLaunch(f) }
	m.form = f
}

// submitLaunch is the end of step 1: check name and model, then go to the
// permissions step, or launch at once when no module was chosen.
func (m *Model) submitLaunch(f *form) tea.Cmd {
	agents := app.LaunchAgents()
	i := f.fields[lfAgent].choice
	if i >= len(agents) { // custom program: today's full form
		m.form = nil
		m.newAgentForm()
		return nil
	}
	pick := agents[i]
	rt := "docker"
	if f.value(lfRuntime) == runLocal {
		rt = "local"
	}
	name := f.value(lfName)
	if err := model.ValidName(name); err != nil {
		f.err = err.Error()
		return f.setFocus(lfName)
	}
	if n := len(f.value(lfTask)); n > model.MaxTask {
		f.err = fmt.Sprintf("instructions are %d bytes; the most is %d", n, model.MaxTask)
		return f.setFocus(lfTask)
	}
	spec := model.ManagedSpec{Provider: pick.Provider, Task: f.value(lfTask)}
	if pick.API() {
		spec.Model = f.value(lfModel)
		if spec.Model == "" {
			f.err = "model is required for " + pick.Provider
			return f.setFocus(lfModel)
		}
	}
	opts := app.LaunchOpts{Name: name, Kind: pick.Kind, Runtime: rt, Spec: spec}
	if picked := f.fields[lfModules].pickedValues(); len(picked) > 0 {
		m.permsStep(f, opts, picked)
		return nil
	}
	return m.startLaunch(f, opts)
}

// startLaunch checks what needs another screen first (presets: parameters and
// a configured module; docker: the listener; the warnings), then asks for a
// missing provider key and launches. f is the form showing the progress.
func (m *Model) startLaunch(f *form, opts app.LaunchOpts) tea.Cmd {
	var warnings []string
	for _, id := range opts.Presets {
		p, _ := app.PresetByID(id)
		if _, err := p.Resolve(opts.PresetParam(p)); err != nil {
			f.err = err.Error()
			return nil
		}
		if err := m.app.PresetReady(p); err != nil {
			m.modal = &modal{
				title: "The " + p.Module + " module is not set up",
				body: []string{"Preset " + p.ID + " needs " + p.Module + " configured first.",
					"Settings (S) has a screen for it. Opening it closes this form and what you entered is lost."},
				opts: []option{
					{"s", "open Settings and leave", func() tea.Cmd { m.form = nil; return m.open(scrSettings) }},
					{"c", "stay here", nil},
				},
				cursor: 1,
			}
			return nil
		}
		if p.Warning != "" {
			warnings = append(warnings, p.Warning)
		}
	}

	if opts.Runtime == "docker" && control.ListenPort(m.app.WS.LiveControl().Listen) == 0 {
		return m.offerDockerListener(f)
	}
	proceed := func() tea.Cmd { return m.launchKey(f, opts) }
	sig := strings.Join(opts.Presets, ",") + "|" + strings.Join(opts.Roles, ",")
	if len(warnings) > 0 && f.confirmed != sig {
		body := []string{}
		for _, w := range warnings {
			body = append(body, errStyle.Render(w), "")
		}
		m.modal = &modal{
			title: "Before launching",
			body:  body,
			opts: []option{
				{"y", "launch anyway", func() tea.Cmd { f.confirmed = sig; return proceed() }},
				{"n", "go back", nil},
			},
			cursor: 1,
		}
		return nil
	}
	return proceed()
}

// offerDockerListener explains that docker agents need the listener and offers
// to turn it on, on the docker bridge address when this machine has one.
func (m *Model) offerDockerListener(f *form) tea.Cmd {
	plan := m.app.PlanDockerListener()
	m.modal = &modal{
		title: "Docker agents need the network listener",
		body: []string{"The supervisor in the container reaches `agentctl serve` over TLS.",
			"Enable it with control.listen = " + plan.Listen + "?", plan.Note + "."},
		opts: []option{
			{"e", "enable " + plan.Listen, func() tea.Cmd {
				if _, err := m.app.EnableDockerListener(); err != nil {
					f.err = err.Error()
					return nil
				}
				m.setFlash(true, "Listener set to %s. Launch again once serve has restarted.", plan.Listen)
				if m.app.HasBuiltinServe() {
					return m.offerServeRestart()
				}
				f.err = "listener saved: restart `agentctl serve`, then launch again"
				return nil
			}},
			{"o", "open Network settings", func() tea.Cmd { m.form = nil; return m.open(scrSetNetwork) }},
			{"c", "cancel", nil},
		},
	}
	return nil
}

// launchKey asks for the provider key when the agent needs one and none is
// stored, in a masked field, then carries on.
func (m *Model) launchKey(f *form, o app.LaunchOpts) tea.Cmd {
	if o.Runtime == "docker" {
		if _, b, err := m.app.ManagedImage(o.Kind, o.Image, o.Spec.Commands); err != nil {
			f.err = err.Error()
			return nil
		} else if b != nil {
			if err := m.app.CheckBuild(b); err != nil {
				var nb *app.ImageNotBuilt
				if errors.As(err, &nb) {
					return m.buildImage(f, b)
				}
				f.err = err.Error()
				return nil
			}
		}
	}
	provider := o.Spec.Provider
	if provider == "" {
		provider = model.ProviderForKind(o.Kind)
	}
	need := o.Kind == model.KindBYOK || o.Runtime == "docker"
	if need && provider != "" && m.st != nil {
		for _, p := range app.ProviderKeysIn(m.st) {
			if p.Name == provider && !p.Set && !(o.Kind == model.KindClaudeCode && app.ClaudeSignInStored(m.st)) {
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
	run := &launchRun{name: o.Name, asks: make(chan launchAsk), done: make(chan launchResult, 1)}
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
		ag, err := launchFunc(a, o)
		run.done <- launchResult{ag, err}
	}()
	return tea.Batch(waitLaunch(run, f, name), m.startBusy("launching "+name+"…", nil))
}

func (m *Model) askBind(msg launchAskMsg) {
	md := &modal{title: fmt.Sprintf("Give role %s to %s", msg.ask.role, msg.run.name)}
	md.body = append([]string{"Plan:"}, planLines(msg.ask.plan)...)
	md.body = append(md.body, "", "Apply these changes?")
	answer := func(ok bool) func() tea.Cmd {
		return func() tea.Cmd {
			msg.ask.reply <- ok
			return waitLaunch(msg.run, msg.f, msg.run.name)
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
		if st := m.st; st != nil && m.form == msg.f && strings.Contains(msg.res.err.Error(), "was not deleted") {
			if ag, err := st.Agent(msg.name); err == nil {
				// The agent exists: close the wizard so nothing can create it twice.
				m.form = nil
				body := append(strings.Split(msg.res.err.Error(), "\n"), "", "Give the missing roles from the agent's page (b).")
				m.modal = &modal{title: "Agent " + msg.name + " was created, but not finished", body: body,
					opts: []option{{"o", "open the agent", func() tea.Cmd { return m.openDetail(ag.ID) }}, {"c", "close", nil}}}
				return loadCmd(m.app)
			}
		}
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

// buildRun streams the output of an image build to the UI.
type buildRun struct {
	kind  string
	lines chan string
	done  chan error
}

func waitBuild(run *buildRun, f *form, kind string) tea.Cmd {
	return func() tea.Msg {
		select {
		case l := <-run.lines:
			return buildLineMsg{run, f, l}
		case err := <-run.done:
			return buildDoneMsg{f, kind, err}
		}
	}
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// buildImage sets the agent image up without asking: the user never has to
// know about images. Progress shows in the busy line.
func (m *Model) buildImage(f *form, b *images.Build) tea.Cmd {
	run := &buildRun{kind: b.Spec.Kind, lines: make(chan string, 256), done: make(chan error, 1)}
	a := m.app
	ctx, cancel := context.WithCancel(context.Background())
	f.onEsc = cancel
	m.cancelBuild = cancel
	go func() {
		_, err := a.EnsureImage(ctx, b, func(p app.ImageProgress) {
			select {
			case run.lines <- p.Text():
			default: // progress only: drop lines when the UI is behind
			}
		})
		run.done <- err
	}()
	f.busy = true
	return tea.Batch(waitBuild(run, f, b.Spec.Kind), m.startBusy("setting up the agent image…", nil))
}

// joinAnd lists names as "a", "a and b", "a, b and c".
func joinAnd(l []string) string {
	switch len(l) {
	case 0:
		return ""
	case 1:
		return l[0]
	}
	return strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
}

// notSetUpBody is what the form says about a module that has no settings yet.
func notSetUpBody(mc app.ModuleChoice) []string {
	b := []string{"An agent can only get " + mc.Label + " roles once the module is configured."}
	if mc.Found > 0 {
		b = append(b, "An account was found on this machine: Settings › Modules (the module store) connects it.")
	}
	return append(b, "Settings (S) has a screen for it. Opening it closes this form and what you entered is lost.")
}
