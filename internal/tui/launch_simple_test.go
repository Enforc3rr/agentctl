package tui

import (
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// openCustom opens the new-agent flow and picks "Custom program…", which hands
// over to the full form.
func openCustom(t *testing.T, m *Model) {
	t.Helper()
	press(t, m, "n")
	m.form.fields[lfAgent].setChoice(customAg)
	press(t, m, "enter")
	if m.form == nil || m.form.title != "New agent" || len(m.form.fields) < 10 {
		t.Fatalf("custom did not open the full form: %+v", m.form)
	}
}

// capture replaces the launch call and returns what the form passed to it.
func capture(t *testing.T) *app.LaunchOpts {
	t.Helper()
	var got app.LaunchOpts
	old := launchFunc
	launchFunc = func(a *app.App, o app.LaunchOpts) (*model.Agent, error) {
		got = o
		return nil, errCaptured
	}
	t.Cleanup(func() { launchFunc = old })
	return &got
}

type capturedErr struct{}

func (capturedErr) Error() string { return "captured" }

var errCaptured = capturedErr{}

func storeKeys(t *testing.T, a *app.App) {
	t.Helper()
	for _, p := range model.Providers {
		if _, err := a.SetProviderKey(p, "sk-test-"+p+"-123456"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSimpleLaunchFiveAgents(t *testing.T) {
	for _, c := range []struct {
		label, name, kind, provider, model string
	}{
		{"Claude Code (CLI)", "claude-code-1", model.KindClaudeCode, "", ""},
		{"Claude API (Anthropic key)", "claude-api-1", model.KindBYOK, model.ProviderAnthropic, agentrun.DefaultAnthropicModel},
		{"Codex (CLI)", "codex-1", model.KindCodex, "", ""},
		{"OpenAI API", "openai-1", model.KindBYOK, model.ProviderOpenAI, agentrun.DefaultOpenAIModel},
		{"OpenRouter API", "openrouter-1", model.KindBYOK, model.ProviderOpenRouter, agentrun.DefaultOpenRouterModel},
	} {
		t.Run(c.label, func(t *testing.T) {
			a := setup(t)
			storeKeys(t, a)
			got := capture(t)
			m := start(t, a)
			press(t, m, "n")
			wantIn(t, m.View(), "New agent", "agent", "runs in", "permissions")
			wantNotIn(t, m.View(), "command", "image", "workdir", "description", "access", "byok")
			m.form.fields[lfAgent].setChoice(c.label)
			m.form.fields[lfAgent].onChange()
			if c.provider == "" {
				wantNotIn(t, m.View(), "model")
			} else {
				wantIn(t, m.View(), "model")
			}
			// This machine: launches run here and need no image.
			m.form.fields[lfRuntime].setChoice(runLocal)
			press(t, m, "ctrl+s")
			if got.Name != c.name || got.Kind != c.kind || got.Spec.Provider != c.provider || got.Spec.Model != c.model ||
				got.Runtime != "local" || got.Image != "" || got.Workdir != "" {
				t.Fatalf("opts %+v", *got)
			}
		})
	}
}

func TestSimpleLaunchDockerDefault(t *testing.T) {
	a := setup(t)
	fakeDocker(t)
	storeKeys(t, a)
	if _, err := a.ConfigSet("control.listen", ":7443"); err != nil {
		t.Fatal(err)
	}
	// Claude Code in docker: the image is picked for the user (not asked).
	got := capture(t)
	m := start(t, a)
	press(t, m, "n", "ctrl+s")
	wantIn(t, m.View(), "agentctl/claude-code:local", "build it now")
	press(t, m, "b")
	if got.Kind != model.KindClaudeCode || got.Runtime != "docker" || got.Image != "" {
		t.Fatalf("opts %+v (flash %q)", *got, m.flash)
	}
}

func TestSimpleLaunchAPIDockerUsesConfiguredImage(t *testing.T) {
	a := setup(t)
	storeKeys(t, a)
	if _, err := a.ConfigSet("control.listen", ":7443"); err != nil {
		t.Fatal(err)
	}
	got := capture(t)
	m := start(t, a)
	press(t, m, "n")
	m.form.fields[lfAgent].setChoice("OpenAI API")
	m.form.fields[lfAgent].onChange()
	m.form.setFocus(lfRuntime)
	wantIn(t, m.View(), "Docker container", "runtime.docker_image")
	press(t, m, "ctrl+s")
	if got.Runtime != "docker" || got.Kind != model.KindBYOK || got.Spec.Provider != "openai" || got.Image != "" {
		t.Fatalf("opts %+v", *got)
	}
	// No image configured: only this machine is offered, and the hint says why.
	a.WS.Config.Runtime.DockerImage = ""
	press(t, m, "esc", "n")
	m.form.fields[lfAgent].setChoice("OpenAI API")
	m.form.fields[lfAgent].onChange()
	m.form.setFocus(lfRuntime)
	wantIn(t, m.View(), "This machine", "set runtime.docker_image")
	wantNotIn(t, m.View(), "Docker container")
}

func TestSimpleLaunchCustomOpensOldForm(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "L")
	m.form.fields[lfAgent].setChoice(customAg)
	wantIn(t, m.View(), "Custom program")
	wantNotIn(t, m.View(), "runs in", "permissions")
	wantIn(t, m.View(), "opens the full form")
	press(t, m, "enter")
	wantIn(t, m.View(), "New agent", "command", "image", "workdir", "description")
}

func TestSimpleLaunchPresetParamsShowAndHide(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "n")
	shown := func() string {
		var out []string
		for _, i := range []int{lfRepos, lfNamespace} {
			if !m.form.fields[i].isHidden() {
				out = append(out, m.form.fields[i].label)
			}
		}
		return strings.Join(out, ",")
	}
	check := func(want string) {
		t.Helper()
		if got := shown(); got != want {
			t.Fatalf("shown %q, want %q", got, want)
		}
		// The drawn form agrees (labels are padded, hints are not matched).
		v := m.View()
		for _, l := range []string{"repositories", "namespace"} {
			has := strings.Contains(v, "  "+l+"  ")
			if has != strings.Contains(want, l) {
				t.Fatalf("%s drawn=%v, want %q:\n%s", l, has, want, v)
			}
		}
	}
	check("")
	pickRole(t, m, "preset:github-read-contents")
	check("repositories")
	pickRole(t, m, "preset:k8s-view")
	check("repositories,namespace")
	pickRole(t, m, "preset:github-read-contents") // untick
	check("namespace")
}

func TestSimpleLaunchMissingKeyPromptsMasked(t *testing.T) {
	a := setup(t)
	fakeManaged(t)
	const key = "sk-simple-KEY-424242"
	m := start(t, a)
	press(t, m, "n")
	m.form.fields[lfAgent].setChoice("Claude API (Anthropic key)")
	m.form.fields[lfAgent].onChange()
	m.form.fields[lfRuntime].setChoice(runLocal)
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "API key for anthropic", "not set yet")
	typeText(t, m, key)
	if strings.Contains(m.View(), key) {
		t.Fatal("key echoed")
	}
	press(t, m, "ctrl+s")
	defer a.StopAgent("claude-api-1")
	if m.screen != scrDetail {
		t.Fatalf("screen %v flash %q", m.screen, m.flash)
	}
	st, _ := a.Load()
	ag, err := st.Agent("claude-api-1")
	if err != nil || ag.Managed.Model != agentrun.DefaultAnthropicModel || st.Secrets["provider/anthropic"] != key {
		t.Fatalf("agent %+v %v", ag, err)
	}
}

func TestSimpleLaunchNameAvoidsExisting(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "claude-code-1", "none")
	mustAgent(t, a, "claude-code-2", "none")
	m := start(t, a)
	press(t, m, "n")
	if got := m.form.fields[lfName].in.Value(); got != "claude-code-3" {
		t.Fatalf("name %q", got)
	}
	m.form.fields[lfAgent].setChoice("Codex (CLI)")
	m.form.fields[lfAgent].onChange()
	if got := m.form.fields[lfName].in.Value(); got != "codex-1" {
		t.Fatalf("name %q", got)
	}
	// An edited name is left alone.
	m.form.fields[lfName].in.SetValue("mine")
	m.form.fields[lfAgent].setChoice("OpenAI API")
	m.form.fields[lfAgent].onChange()
	if got := m.form.fields[lfName].in.Value(); got != "mine" {
		t.Fatalf("name %q", got)
	}
	// Validation still applies.
	m.form.fields[lfName].in.SetValue("bad name")
	press(t, m, "ctrl+s")
	wantIn(t, m.form.view(100, 30), "name")
	if m.form.err == "" {
		t.Fatal("no error for a bad name")
	}
}

func TestSimpleLaunchFits80x24(t *testing.T) {
	a := setup(t)
	mustRole(t, a, "reader", "echo:read")
	m := start(t, a)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	for _, label := range []string{"Claude Code (CLI)", "OpenRouter API", customAg} {
		press(t, m, "n")
		m.form.fields[lfAgent].setChoice(label)
		m.form.fields[lfAgent].onChange()
		pickRole(t, m, "preset:github-read-contents")
		pickRole(t, m, "preset:k8s-view")
		for _, focus := range []int{lfAgent, lfName, lfTask} {
			m.form.setFocus(focus)
			v := m.View()
			lines := strings.Split(v, "\n")
			if len(lines) > 24 {
				t.Fatalf("%s: %d lines:\n%s", label, len(lines), v)
			}
			for _, l := range lines {
				if w := lipgloss.Width(l); w > 80 {
					t.Fatalf("%s: line of %d columns: %q", label, w, l)
				}
			}
			wantIn(t, v, "agent")
			if focus != lfAgent && label == customAg {
				continue
			}
		}
		press(t, m, "esc")
	}
}

func TestSimpleLaunchHappyPathWithRole(t *testing.T) {
	a := setup(t)
	fakeManaged(t)
	mustRole(t, a, "reader", "echo:read")
	m := start(t, a)
	press(t, m, "L")
	m.form.fields[lfRuntime].setChoice(runLocal)
	m.form.setFocus(lfRoles)
	m.form.fields[lfRoles].setChoice("reader")
	press(t, m, " ")
	wantIn(t, m.View(), "[x] role: reader (echo)")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "Bind claude-code-1 to reader", "Plan:")
	press(t, m, "y")
	defer a.StopAgent("claude-code-1")
	if m.screen != scrDetail || m.form != nil {
		t.Fatalf("screen %v form %v (flash %v)", m.screen, m.form, m.flash)
	}
	st, _ := a.Load()
	ag, err := st.Agent("claude-code-1")
	if err != nil || ag.Managed == nil || ag.Managed.Access != model.AccessEdit || ag.Runtime.Type != "local" {
		t.Fatalf("agent %+v %v", ag, err)
	}
	if len(st.BindingsForAgent(ag.ID)) != 1 {
		t.Fatal("role not bound")
	}
}

func TestSimpleLaunchDeclinedBindStopsWithNextStep(t *testing.T) {
	a := setup(t)
	fakeManaged(t)
	mustRole(t, a, "reader", "echo:read")
	m := start(t, a)
	press(t, m, "n")
	m.form.fields[lfRuntime].setChoice(runLocal)
	m.form.setFocus(lfRoles)
	m.form.fields[lfRoles].setChoice("reader")
	press(t, m, " ")
	press(t, m, "ctrl+s", "esc") // esc on the plan declines it
	if m.form == nil || !strings.Contains(m.form.err, "agentctl bind claude-code-1 reader") {
		t.Fatalf("form %+v", m.form)
	}
}

func TestSimpleLaunchDockerNeedsListener(t *testing.T) {
	a := setup(t)
	fakeManaged(t)
	m := start(t, a)
	press(t, m, "n", "ctrl+s")
	wantIn(t, m.View(), "Docker agents need the network listener")
	press(t, m, "o")
	if m.screen != scrSetNetwork || m.form != nil {
		t.Fatalf("screen %v", m.screen)
	}
}

func TestSimpleLaunchModelRequired(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "n")
	m.form.fields[lfAgent].setChoice("OpenAI API")
	m.form.fields[lfAgent].onChange()
	m.form.fields[lfRuntime].setChoice(runLocal)
	m.form.fields[lfModel].in.SetValue("")
	press(t, m, "ctrl+s")
	wantIn(t, m.form.view(100, 30), "model is required for openai")
}

func TestSimpleLaunchPermissionLabelsWrapAndHint(t *testing.T) {
	a := setup(t)
	mustRole(t, a, "reader", "echo:read")
	m := start(t, a)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	press(t, m, "n")
	m.form.setFocus(lfRoles)
	v := m.View()
	wantIn(t, v, "[ ] AWS: read everything", "[ ] AWS: view settings only", "↓ ")
	wantNotIn(t, v, "preset:")
	m.form.fields[lfRoles].setChoice("preset:k8s-view")
	wantIn(t, m.View(), "[ ] Kubernetes: view a namespace", "↑ ")
	m.form.fields[lfRoles].setChoice("preset:aws-read-all")
	// The hint explains the highlighted item in plain words.
	m.form.fields[lfRoles].setChoice("preset:aws-read-all")
	wantIn(t, m.View(), "read-only access to everything in the AWS account")
	// Wrapped lines start under the first checkbox, never at the border.
	col := -1
	lines := strings.Split(v, "\n")
	for i, l := range lines {
		if strings.Contains(l, "permissions") {
			col = strings.Index(l, "[")
			col = len([]rune(l[:col]))
			if col < 0 {
				t.Fatal("no checkbox on the permissions line")
			}
			for _, next := range lines[i+1:] {
				if !strings.Contains(next, "[ ]") {
					break
				}
				if got := len([]rune(next[:strings.Index(next, "[")])); got != col {
					t.Fatalf("continuation at column %d, want %d:\n%s", got, col, v)
				}
			}
			break
		}
	}
	if col < 0 {
		t.Fatalf("no permissions row:\n%s", v)
	}
	// The value passed on is the id, not the label.
	press(t, m, " ")
	if got := m.form.value(lfRoles); got != "preset:aws-read-all" {
		t.Fatalf("value %q", got)
	}
	for _, l := range lines {
		if w := lipgloss.Width(l); w > 80 {
			t.Fatalf("line of %d columns: %q", w, l)
		}
	}
}

func TestSimpleLaunchModelIsPerProvider(t *testing.T) {
	a := setup(t)
	storeKeys(t, a)
	m := start(t, a)
	press(t, m, "n")
	pick := func(label string) {
		m.form.fields[lfAgent].setChoice(label)
		m.form.fields[lfAgent].onChange()
	}
	model := func() string { return m.form.fields[lfModel].in.Value() }
	pick("OpenAI API")
	m.form.fields[lfModel].in.SetValue("my-openai-model")
	pick("Claude API (Anthropic key)")
	if got := model(); got != agentrun.DefaultAnthropicModel {
		t.Fatalf("anthropic shows %q", got)
	}
	pick("OpenRouter API")
	if got := model(); got != agentrun.DefaultOpenRouterModel {
		t.Fatalf("openrouter shows %q", got)
	}
	pick("Codex (CLI)") // a CLI agent in between keeps nothing
	pick("OpenAI API")
	if got := model(); got != "my-openai-model" {
		t.Fatalf("openai shows %q, want the typed value back", got)
	}
	// What anthropic submits is anthropic's own model.
	got := capture(t)
	pick("Claude API (Anthropic key)")
	m.form.fields[lfRuntime].setChoice(runLocal)
	press(t, m, "ctrl+s")
	if got.Spec.Provider != "anthropic" || got.Spec.Model != agentrun.DefaultAnthropicModel {
		t.Fatalf("opts %+v", *got)
	}
}

func TestSimpleLaunchManyRolesFit80x24(t *testing.T) {
	a := setup(t)
	for i := 0; i < 10; i++ {
		mustRole(t, a, fmt.Sprintf("role-number-%d", i), "echo:read")
	}
	m := start(t, a)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	press(t, m, "n")
	for _, id := range []string{"preset:aws-read-all", "preset:aws-view-only", "preset:gcp-viewer", "preset:github-read-contents", "preset:k8s-view"} {
		pickRole(t, m, id)
	}
	m.form.setFocus(lfRoles)
	m.form.fields[lfRoles].choice = 0
	for step := 0; step < len(m.form.fields[lfRoles].choices); step++ {
		v := m.View()
		lines := strings.Split(v, "\n")
		if len(lines) > 24 {
			t.Fatalf("step %d: %d lines:\n%s", step, len(lines), v)
		}
		wantIn(t, v, "╰", "ctrl+s", "permissions")
		rows := 0
		for _, l := range lines {
			if strings.Contains(l, "[ ]") || strings.Contains(l, "[x]") {
				rows++
			}
		}
		if rows > 3 {
			t.Fatalf("step %d: %d permission rows:\n%s", step, rows, v)
		}
		if step == 0 {
			wantIn(t, v, "↓ ")
			wantNotIn(t, v, "↑ ")
		}
		press(t, m, "right")
	}
	// The cursor is always visible; the long warning is cut to three lines.
	m.form.fields[lfRoles].setChoice("preset:aws-read-all")
	v := m.View()
	wantIn(t, v, "╰", "read-only access to everything in the AWS account")
	if len(strings.Split(v, "\n")) > 24 {
		t.Fatalf("too tall:\n%s", v)
	}
}

func TestWrapHintCapsLines(t *testing.T) {
	got := wrapHint("one two three four five six seven eight nine ten eleven twelve\nWarning: a b c d e f g h i j k l m n o p", 20, 3)
	if len(got) != 3 || !strings.HasSuffix(got[2], "…") {
		t.Fatalf("%q", got)
	}
	for _, l := range got {
		if lipgloss.Width(l) > 20 {
			t.Fatalf("too wide: %q", l)
		}
	}
	if got := wrapHint("short", 20, 3); len(got) != 1 || got[0] != "short" {
		t.Fatalf("%q", got)
	}
}

func TestMultiSelectKeysInFooter(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "n")
	m.form.setFocus(lfRoles)
	wantIn(t, m.View(), "space", "toggle")
	wantNotIn(t, m.View(), "(←/→ move, space toggles)")
	m.form.setFocus(lfAgent)
	wantNotIn(t, m.View(), "toggle")
}
