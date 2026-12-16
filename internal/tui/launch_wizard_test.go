package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// namedFake stands in for a built-in module (aws, github, ...) so the wizard
// has them to list; the real ones are not linked into this test binary.
type namedFake struct {
	editFake
	name string
}

func (n namedFake) Info() module.Info { return module.Info{Name: n.name} }

// withModules registers stand-ins for built-in modules for one test.
func withModules(t *testing.T, names ...string) {
	t.Helper()
	for _, n := range names {
		module.Register(namedFake{name: n})
		t.Cleanup(func() { module.Unregister(n) })
	}
}

// configure marks modules as set up (the wizard only offers their roles).
func configure(a *app.App, mods ...string) {
	if a.WS.Config.Modules == nil {
		a.WS.Config.Modules = map[string]map[string]any{}
	}
	for _, mod := range mods {
		a.WS.Config.Modules[mod] = map[string]any{"configured": "yes"}
	}
}

func tickModule(t *testing.T, m *Model, name string) {
	t.Helper()
	fl := m.form.fields[lfModules]
	for i, c := range fl.choices {
		if c == name {
			fl.choice = i
			m.form.setFocus(lfModules)
			press(t, m, " ")
			return
		}
	}
	t.Fatalf("no module %q in %v", name, fl.choices)
}

func perms(t *testing.T, m *Model) *permsStep {
	t.Helper()
	if m.form == nil {
		t.Fatalf("no form open (modal %v, flash %q)", m.modal != nil, m.flash)
	}
	p, ok := m.form.ext.(*permsStep)
	if !ok {
		t.Fatalf("not on step 2: %q", m.form.title)
	}
	return p
}

// toggleOpt moves the cursor to the option titled title and presses space.
func toggleOpt(t *testing.T, m *Model, title string) {
	t.Helper()
	p := perms(t, m)
	for i, r := range p.rows() {
		if (r.opt == nil && title == "New role…") || (r.opt != nil && !r.param && r.opt.Title == title) {
			p.cur = i
			p.syncFocus()
			press(t, m, " ")
			return
		}
	}
	t.Fatalf("no option %q", title)
}

func TestWizardStep1ListsModulesAndInstructions(t *testing.T) {
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	configure(a, "aws", "echo")
	m := start(t, a)
	press(t, m, "n")
	v := stripANSI(m.View())
	wantIn(t, v, "name", "agent", "runs in", "modules", "instructions", "AWS", "GCP", "not set up", "(plugin)", "Step 1 of 2", "No modules ticked", "e.g. Review open PRs")
	wantNotIn(t, v, "permissions")
	// Field order: name, agent, runs in, modules, instructions.
	var got []string
	for _, i := range m.form.shown() {
		got = append(got, m.form.fields[i].label)
	}
	if strings.Join(got, ",") != "name,agent,runs in,modules,instructions" {
		t.Fatalf("fields %v", got)
	}
}

func TestWizardNoModulesLaunchesAtOnce(t *testing.T) {
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	got := capture(t)
	m := start(t, a)
	press(t, m, "n")
	m.form.fields[lfRuntime].setChoice(runLocal)
	m.form.fields[lfTask].in.SetValue("Review open PRs")
	press(t, m, "ctrl+s")
	if got.Name != "claude-code-1" || got.Spec.Task != "Review open PRs" || len(got.Roles) != 0 || len(got.Presets) != 0 {
		t.Fatalf("opts %+v", *got)
	}
}

func TestWizardUnconfiguredModuleOffersSettings(t *testing.T) {
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	m := start(t, a)
	press(t, m, "L")
	tickModule(t, m, "aws")
	wantIn(t, m.View(), "The AWS module is not set up", "open Settings")
	if len(m.form.fields[lfModules].pickedValues()) != 0 {
		t.Fatal("an unconfigured module got ticked")
	}
	press(t, m, "s")
	if m.screen != scrSettings || m.form != nil {
		t.Fatalf("screen %v form %v", m.screen, m.form)
	}
}

func TestWizardStep2ListsRolesThenPresets(t *testing.T) {
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	configure(a, "echo", "aws")
	mustRole(t, a, "reader", "echo:read")
	mustRole(t, a, "bound-one", "echo:write")
	mustAgent(t, a, "other", "none")
	if _, err := a.Bind("other", "bound-one", ""); err != nil {
		t.Fatal(err)
	}
	m := start(t, a)
	press(t, m, "n")
	tickModule(t, m, "echo")
	tickModule(t, m, "aws")
	press(t, m, "ctrl+s")
	p := perms(t, m)
	wantIn(t, stripANSI(m.View()), "Permissions for claude-code-1", "echo", "AWS", "bound-one", "reader", "AWS: read everything", "aws-read-all", "preset", "+ New AWS role…", "Step 2 of 2", "will get:")
	var titles []string
	for _, r := range p.rows() {
		if r.sec.mod.Name == "echo" && r.opt != nil {
			titles = append(titles, r.opt.Title)
		}
	}
	if strings.Join(titles, ",") != "bound-one,reader" { // bound to another agent first
		t.Fatalf("echo order %v", titles)
	}
}

func TestWizardBackKeepsStep1(t *testing.T) {
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	configure(a, "echo")
	m := start(t, a)
	press(t, m, "n")
	nameIt(t, m, "keeper")
	m.form.fields[lfTask].in.SetValue("do it")
	tickModule(t, m, "echo")
	press(t, m, "ctrl+s")
	perms(t, m)
	press(t, m, "esc")
	if m.form == nil || m.form.title != "New agent" || m.form.value(lfName) != "keeper" || m.form.value(lfTask) != "do it" ||
		strings.Join(m.form.fields[lfModules].pickedValues(), ",") != "echo" {
		t.Fatalf("step 1 lost its values: %+v", m.form)
	}
}

func TestWizardSeveralRolesBound(t *testing.T) {
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	fakeManaged(t)
	configure(a, "echo")
	mustRole(t, a, "reader", "echo:read")
	mustRole(t, a, "writer", "echo:write")
	m := start(t, a)
	press(t, m, "L")
	m.form.fields[lfRuntime].setChoice(runLocal)
	tickModule(t, m, "echo")
	wantIn(t, stripANSI(m.View()), "Next: choose roles for echo")
	press(t, m, "enter") // enter goes to step 2 from any field
	toggleOpt(t, m, "reader")
	toggleOpt(t, m, "writer")
	wantIn(t, stripANSI(m.View()), "[x] reader", "[x] writer", "2 selected", "will get: reader, writer")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "Give role reader to claude-code-1")
	press(t, m, "y")
	wantIn(t, m.View(), "Give role writer to claude-code-1")
	press(t, m, "y")
	defer a.StopAgent("claude-code-1")
	if m.screen != scrDetail || m.form != nil {
		t.Fatalf("screen %v form %v (flash %q)", m.screen, m.form, m.flash)
	}
	st, _ := a.Load()
	ag, err := st.Agent("claude-code-1")
	if err != nil || len(st.BindingsForAgent(ag.ID)) != 2 {
		t.Fatalf("agent %+v %v", ag, err)
	}
}

func TestWizardDeclinedBindKeepsAgentAndNamesRole(t *testing.T) {
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	fakeManaged(t)
	configure(a, "echo")
	mustRole(t, a, "reader", "echo:read")
	m := start(t, a)
	press(t, m, "n")
	m.form.fields[lfRuntime].setChoice(runLocal)
	tickModule(t, m, "echo")
	press(t, m, "ctrl+s")
	toggleOpt(t, m, "reader")
	press(t, m, "ctrl+s", "esc") // esc on the plan declines it
	if m.form != nil || m.modal == nil {
		t.Fatalf("the wizard should close with a result: form %+v", m.form)
	}
	v := stripANSI(m.View())
	wantIn(t, v, "was created, but not finished", "agent's page (b)")
	wantIn(t, strings.Join(m.modal.body, "\n"), "agentctl bind claude-code-1 reader", "reader failed")
	st, _ := a.Load()
	if _, err := st.Agent("claude-code-1"); err != nil {
		t.Fatal("the agent was not kept")
	}
	press(t, m, "ctrl+s") // nothing to create twice
	if m.form != nil {
		t.Fatal("a form is open again")
	}
}

func TestWizardBackAndForwardKeepsTicks(t *testing.T) {
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	configure(a, "echo", "github", "kubernetes")
	mustRole(t, a, "reader", "echo:read")
	m := start(t, a)
	press(t, m, "n")
	tickModule(t, m, "echo")
	tickModule(t, m, "github")
	tickModule(t, m, "kubernetes")
	press(t, m, "ctrl+s")
	toggleOpt(t, m, "reader")
	toggleOpt(t, m, "GitHub: read repositories")
	typeText(t, m, "acme/api")
	toggleOpt(t, m, "Kubernetes: view a namespace")
	press(t, m, "esc")
	tickModule(t, m, "kubernetes") // untick one module
	press(t, m, "ctrl+s")
	p := perms(t, m)
	if len(p.secs) != 2 {
		t.Fatalf("sections %d", len(p.secs))
	}
	for _, r := range p.rows() {
		if r.opt == nil || r.param {
			continue
		}
		switch r.opt.Title {
		case "reader":
			if !r.opt.picked {
				t.Fatal("reader tick lost")
			}
		case "GitHub: read repositories":
			if !r.opt.picked || r.opt.in.Value() != "acme/api" {
				t.Fatalf("github preset lost: %v %q", r.opt.picked, r.opt.in.Value())
			}
		}
	}
	// A module ticked again starts fresh.
	press(t, m, "esc")
	tickModule(t, m, "kubernetes")
	press(t, m, "ctrl+s")
	for _, r := range perms(t, m).rows() {
		if r.opt != nil && r.opt.Title == "Kubernetes: view a namespace" && r.opt.picked {
			t.Fatal("dropped module kept its tick")
		}
	}
}

func TestLaunchPresetArgsAreKeyedByPreset(t *testing.T) {
	// Two presets sharing a parameter name keep their own values.
	p1, p2 := app.Preset{ID: "one", Param: "repositories"}, app.Preset{ID: "two", Param: "repositories"}
	o := app.LaunchOpts{PresetArgs: map[string]map[string]string{"one": {"repositories": "a"}, "two": {"repositories": "b"}}, PresetParams: map[string]string{"repositories": "z"}}
	if o.PresetParam(p1) != "a" || o.PresetParam(p2) != "b" {
		t.Fatalf("%q %q", o.PresetParam(p1), o.PresetParam(p2))
	}
	if (app.LaunchOpts{PresetParams: map[string]string{"repositories": "z"}}).PresetParam(p1) != "z" {
		t.Fatal("PresetParams fallback lost")
	}
}

func TestWizardInstructionsTooLongInline(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "n")
	m.form.fields[lfTask].in.SetValue(strings.Repeat("x", model.MaxTask+1))
	press(t, m, "ctrl+s")
	if !strings.Contains(m.form.err, "instructions") || m.form.focus != lfTask {
		t.Fatalf("err %q focus %d", m.form.err, m.form.focus)
	}
}

func TestWizardCancelledRoleFormDropsHook(t *testing.T) {
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	configure(a, "echo")
	m := start(t, a)
	press(t, m, "n")
	tickModule(t, m, "echo")
	press(t, m, "ctrl+s")
	toggleOpt(t, m, "New role…")
	press(t, m, "esc")
	if len(newRoleHooks) != 0 {
		t.Fatalf("hooks leaked: %d", len(newRoleHooks))
	}
	perms(t, m)
}

func TestWizardPresetWarningAndLaunchOpts(t *testing.T) {
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	configure(a, "aws")
	got := capture(t)
	m := start(t, a)
	press(t, m, "n")
	m.form.fields[lfRuntime].setChoice(runLocal)
	tickModule(t, m, "aws")
	press(t, m, "ctrl+s")
	toggleOpt(t, m, "AWS: read everything")
	wantIn(t, stripANSI(m.View()), "! ReadOnlyAccess can read")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "Before launching")
	press(t, m, "y")
	if len(got.Presets) != 1 || got.Presets[0] != "aws-read-all" || len(got.Roles) != 0 {
		t.Fatalf("opts %+v", *got)
	}
}

func TestWizardPresetParameterInline(t *testing.T) {
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	configure(a, "github", "kubernetes")
	got := capture(t)
	m := start(t, a)
	press(t, m, "n")
	m.form.fields[lfRuntime].setChoice(runLocal)
	tickModule(t, m, "github")
	tickModule(t, m, "kubernetes")
	press(t, m, "ctrl+s")
	toggleOpt(t, m, "GitHub: read repositories")
	toggleOpt(t, m, "Kubernetes: view a namespace")
	v := stripANSI(m.View())
	wantIn(t, v, "repositories:", "namespace:")
	if p := perms(t, m); !p.rows()[p.cur].param {
		t.Fatal("cursor should be on the new parameter row")
	}
	// The repositories are required.
	press(t, m, "ctrl+s")
	wantIn(t, stripANSI(m.View()), "needs repositories")
	typeText(t, m, "acme/api")
	press(t, m, "ctrl+s", "y")
	if got.PresetArgs["github-read-contents"]["repositories"] != "acme/api" || got.PresetArgs["k8s-view"]["namespace"] != "default" || len(got.Presets) != 2 {
		t.Fatalf("opts %+v", *got)
	}
	// Unticking drops the row again.
	toggleOpt(t, m, "GitHub: read repositories")
	wantNotIn(t, stripANSI(m.View()), "repositories:")
}

func TestWizardNewRoleComesBackTicked(t *testing.T) {
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	configure(a, "echo")
	m := start(t, a)
	press(t, m, "n")
	tickModule(t, m, "echo")
	press(t, m, "ctrl+s")
	toggleOpt(t, m, "New role…")
	if m.form == nil || m.form.title != "New echo role" {
		t.Fatalf("form %+v", m.form)
	}
	// Cancel: back to step 2.
	press(t, m, "esc")
	perms(t, m)
	toggleOpt(t, m, "New role…")
	nameIt(t, m, "fresh")
	m.form.fields[2].in.SetValue("[echo:read]")
	press(t, m, "ctrl+s")
	if m.form == nil || m.form.title != "Permissions for claude-code-1" {
		t.Fatalf("not back on step 2: %+v (flash %q)", m.form, m.flash)
	}
	wantIn(t, stripANSI(m.View()), "[x] fresh")
	st, _ := a.Load()
	if _, err := st.Role("fresh"); err != nil {
		t.Fatal(err)
	}
}

func TestWizardNoRolesChosenCreatesAgentWithoutAccess(t *testing.T) {
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	fakeManaged(t)
	configure(a, "echo")
	got := capture(t)
	m := start(t, a)
	press(t, m, "n")
	m.form.fields[lfRuntime].setChoice(runLocal)
	tickModule(t, m, "echo")
	press(t, m, "ctrl+s")
	wantIn(t, stripANSI(m.View()), "claude-code-1 will get: no cloud access")
	press(t, m, "ctrl+s")
	if got.Name != "claude-code-1" || len(got.Roles) != 0 {
		t.Fatalf("opts %+v", *got)
	}
}

func TestWizardDockerListenerOnStep2(t *testing.T) {
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	fakeManaged(t)
	configure(a, "echo")
	m := start(t, a)
	press(t, m, "n")
	tickModule(t, m, "echo")
	press(t, m, "ctrl+s", "ctrl+s")
	wantIn(t, m.View(), "Docker agents need the network listener")
}

func TestWizardFitsSmallAndLarge(t *testing.T) {
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	configure(a, "echo", "aws", "gcp", "github", "kubernetes")
	for i := 0; i < 6; i++ {
		mustRole(t, a, "role-number-"+string(rune('a'+i)), "echo:read")
	}
	for _, sz := range [][2]int{{120, 36}, {80, 24}} {
		m := start(t, a)
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		press(t, m, "n")
		for _, mod := range []string{"echo", "aws", "gcp", "github", "kubernetes"} {
			tickModule(t, m, mod)
		}
		press(t, m, "ctrl+s")
		p := perms(t, m)
		toggleOpt(t, m, "AWS: read everything")
		for i := range p.rows() {
			p.cur = i
			p.syncFocus()
			v := m.View()
			lines := strings.Split(v, "\n")
			if len(lines) > sz[1] {
				t.Fatalf("%dx%d row %d: %d lines:\n%s", sz[0], sz[1], i, len(lines), v)
			}
			for _, l := range lines {
				if w := lipgloss.Width(l); w > sz[0] {
					t.Fatalf("%dx%d: line of %d columns: %q", sz[0], sz[1], w, l)
				}
			}
			wantIn(t, stripANSI(v), "╰", "create agent")
			// The cursor row is always on screen.
			r := p.rows()[i]
			if r.opt != nil && !r.param && !strings.Contains(stripANSI(v), r.opt.Title) {
				t.Fatalf("%dx%d: cursor row %q not visible:\n%s", sz[0], sz[1], r.opt.Title, v)
			}
		}
	}
}

func TestWizardCustomStillOpensOldForm(t *testing.T) {
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	m := start(t, a)
	openCustom(t, m)
	wantNotIn(t, m.View(), "modules")
	_ = model.KindCustom
}
