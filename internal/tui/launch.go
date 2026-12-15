package tui

import (
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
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
	lfKind = iota
	lfName
	lfAccess
	lfRuntime
	lfImage
	lfWorkdir
	lfProvider
	lfModel
	lfTask
	lfRoles
	lfRepos
	lfNamespace
)

// presetPrefix marks a preset among the choices of the roles field; role names
// cannot contain a colon, so it never clashes with a role.
const presetPrefix = "preset:"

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
	case buildLineMsg:
		m.busy = "building: " + clip(msg.line, 70)
		return waitBuild(msg.run, msg.f, msg.run.kind), true
	case buildDoneMsg:
		m.busy = ""
		msg.f.busy = false
		if msg.err != nil {
			msg.f.err = msg.err.Error()
			return nil, true
		}
		m.setFlash(true, "Built %s.", images.Tag(msg.kind))
		return msg.f.trySubmit(), true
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
	f.addChoice("runtime", "local runs on this machine; docker runs in a container and needs the network listener (offered when launching)", "local", "docker")
	img := f.add("image", "", "", false)
	img.hintFn = func(*field) string {
		k := f.value(lfKind)
		if f.value(lfRuntime) != "docker" {
			return "docker only"
		}
		if t := images.Tag(k); t != "" {
			return "empty: " + t + " (built here with `agentctl image build " + k + "`, offered when missing)"
		}
		return "empty: the workspace default image (runtime.docker_image)"
	}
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
	for _, p := range app.Presets() {
		roles = append(roles, presetPrefix+p.ID)
	}
	rf := f.addMulti("roles", "", roles...)
	rf.hintFn = func(fl *field) string {
		c := fl.choices[fl.choice]
		if id, ok := strings.CutPrefix(c, presetPrefix); ok {
			if p, ok := app.PresetByID(id); ok {
				h := p.Title + ": " + p.Description + " (space picks; a role is created if needed)"
				if p.Warning != "" {
					h = "WARNING " + p.Warning + " " + h
				}
				return h
			}
		}
		return "space picks roles to bind before it starts (each shows its plan first); presets create the role for you; none is fine"
	}
	f.add("repositories", "api, web", "github-read-contents preset only: repository names, comma separated", false)
	f.add("namespace", "default", "k8s-view preset only: the namespace (default: default)", false)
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
	var roles, presets []string
	for _, v := range strings.Split(f.value(lfRoles), ",") {
		if id, ok := strings.CutPrefix(v, presetPrefix); ok {
			presets = append(presets, id)
		} else if v != "" {
			roles = append(roles, v)
		}
	}
	opts := app.LaunchOpts{Name: name, Kind: kind, Runtime: rt, Workdir: workdir, Roles: roles, Presets: presets, Spec: spec,
		PresetParams: map[string]string{"repositories": f.value(lfRepos), "namespace": f.value(lfNamespace)}}
	if rt == "docker" {
		opts.Image = f.value(lfImage)
	} else if f.value(lfImage) != "" {
		f.err = "an image only applies with the docker runtime"
		return f.setFocus(lfImage)
	}

	// Presets: check them here so a missing parameter or module is fixed in
	// the form, and an unconfigured module sends the user to Settings.
	var warnings []string
	for _, id := range presets {
		p, _ := app.PresetByID(id)
		if _, err := p.Resolve(opts.PresetParams[p.Param]); err != nil {
			f.err = err.Error()
			if p.Param == "repositories" {
				return f.setFocus(lfRepos)
			}
			return f.setFocus(lfNamespace)
		}
		if err := m.app.PresetReady(p); err != nil {
			m.modal = &modal{
				title: "The " + p.Module + " module is not set up",
				body:  []string{"Preset " + p.ID + " needs " + p.Module + " configured first.", "Settings (S) has a screen for it."},
				opts: []option{
					{"s", "open Settings", func() tea.Cmd { m.form = nil; return m.open(scrSettings) }},
					{"c", "cancel", nil},
				},
			}
			return nil
		}
		if p.Warning != "" {
			warnings = append(warnings, p.Warning)
		}
	}

	if rt == "docker" && control.ListenPort(m.app.WS.LiveControl().Listen) == 0 {
		return m.offerDockerListener(f)
	}
	proceed := func() tea.Cmd { return m.launchKey(f, opts) }
	if spec.Access == model.AccessFull {
		warnings = append(warnings, "Full access: no tool restrictions, the agent can run any command as your user, inside its folder or not.")
	}
	if len(warnings) > 0 && f.confirmed != f.signature() {
		body := []string{}
		for _, w := range warnings {
			body = append(body, errStyle.Render(w), "")
		}
		m.modal = &modal{
			title: "Before launching",
			body:  body,
			opts: []option{
				{"y", "launch anyway", func() tea.Cmd { f.confirmed = f.signature(); return proceed() }},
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
		if tag := images.Tag(o.Kind); tag != "" && (o.Image == "" || o.Image == tag) {
			if err := m.app.CheckImage(o.Kind); err != nil {
				var nb *app.ImageNotBuilt
				if errors.As(err, &nb) {
					return m.offerBuild(f, o.Kind, tag, nb.Untrusted)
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

// offerBuild asks to build the default image for a kind when it is missing.
func (m *Model) offerBuild(f *form, kind, tag string, untrusted bool) tea.Cmd {
	title := "The " + kind + " image is not built"
	if untrusted {
		title = "The " + kind + " image was not built by agentctl"
	}
	m.modal = &modal{
		title: title,
		body: []string{tag + " is not on this machine. agentctl can build it now from its embedded Dockerfile",
			"(a pinned node image plus the " + kind + " CLI; needs network, about a minute)."},
		opts: []option{
			{"b", "build it now", func() tea.Cmd {
				run := &buildRun{kind: kind, lines: make(chan string, 256), done: make(chan error, 1)}
				a := m.app
				go func() {
					_, err := a.BuildImage(kind, func(l string) {
						select {
						case run.lines <- l:
						default: // progress only: drop lines when the UI is behind
						}
					})
					run.done <- err
				}()
				f.busy = true
				return tea.Batch(waitBuild(run, f, kind), m.startBusy("building "+tag+"…", nil))
			}},
			{"c", "cancel", nil},
		},
	}
	return nil
}
