package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/Enforc3rr/agentctl/internal/modules/aws"
)

// pickRole ticks the roles choice labelled label.
func pickRole(t *testing.T, m *Model, label string) {
	t.Helper()
	fl := m.form.fields[lfRoles]
	for i, c := range fl.choices {
		if c == label {
			fl.choice = i
			m.form.setFocus(lfRoles)
			press(t, m, " ")
			return
		}
	}
	t.Fatalf("no choice %q in %v", label, fl.choices)
}

func nameIt(t *testing.T, m *Model, name string) {
	t.Helper()
	m.form.setFocus(lfName)
	typeText(t, m, name)
}

func TestLaunchPresetUnconfiguredModuleOffersSettings(t *testing.T) {
	a := setup(t)
	fakeManaged(t)
	m := start(t, a)
	press(t, m, "L")
	wantIn(t, m.View(), "preset:aws-read-all")
	nameIt(t, m, "pre1")
	pickRole(t, m, "preset:aws-read-all")
	wantIn(t, m.View(), "WARNING ReadOnlyAccess can read your data")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "The aws module is not set up", "open Settings")
	press(t, m, "s")
	if m.screen != scrSettings || m.form != nil {
		t.Fatalf("screen %v form %v", m.screen, m.form)
	}
	st, _ := a.Load()
	if len(st.Agents) != 0 || len(st.Roles) != 0 {
		t.Fatal("something was created")
	}
}

func TestLaunchPresetNeedsItsParameter(t *testing.T) {
	a := setup(t)
	fakeManaged(t)
	m := start(t, a)
	press(t, m, "L")
	nameIt(t, m, "pre2")
	pickRole(t, m, "preset:github-read-contents")
	press(t, m, "ctrl+s")
	wantIn(t, m.form.view(100, 40), "needs repositories")
}

func TestLaunchPresetWarnsThenCreatesRoleAndBinds(t *testing.T) {
	a := setup(t)
	fakeManaged(t)
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	// An endpoint nothing listens on: the plan fails fast, which is the error path.
	for k, v := range map[string]string{"modules.aws.region": "us-east-1", "modules.aws.endpoint": "http://127.0.0.1:1"} {
		if _, err := a.ConfigSet(k, v); err != nil {
			t.Fatal(err)
		}
	}
	m := start(t, a)
	press(t, m, "L")
	nameIt(t, m, "pre3")
	pickRole(t, m, "preset:aws-read-all")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "Before launching", "ReadOnlyAccess can read your data")
	press(t, m, "y")
	st, _ := a.Load()
	r, err := st.Role("aws-read-all")
	if err != nil || r.Module != "aws" {
		t.Fatalf("role not created: %v", err)
	}
	if _, err := st.Agent("pre3"); err != nil {
		t.Fatal("agent should exist even though the bind failed")
	}
	if m.form == nil || !strings.Contains(m.form.err, "agentctl bind pre3 aws-read-all") {
		t.Fatalf("form %+v", m.form)
	}
}

// fakeDocker is a docker CLI stand-in: images exist after `build`, bridge
// lookups fail (so the listener falls back to every interface).
func fakeDocker(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	marker := filepath.Join(dir, "built")
	script := `#!/bin/sh
case "$1" in
version) echo 27.0.0 ;;
image) if [ -f ` + marker + ` ]; then echo sha256:abc; else echo "Error: No such image: $4" >&2; exit 1; fi ;;
build) echo "#1 [1/3] FROM node:22-slim"; echo "#2 npm install -g codex"; touch ` + marker + ` ;;
network) exit 1 ;;
*) exit 1 ;;
esac
`
	p := filepath.Join(dir, "docker")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_DOCKER", p)
}

func TestLaunchDockerOffersListenerThenImageBuild(t *testing.T) {
	a := setup(t)
	fakeManaged(t)
	fakeDocker(t)
	m := start(t, a)
	press(t, m, "L")
	nameIt(t, m, "dk1")
	m.form.fields[lfKind].setChoice("codex")
	m.form.fields[lfRuntime].setChoice("docker")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "Docker agents need the network listener", "control.listen = ", "enable")
	press(t, m, "e")
	if got := a.WS.LiveControl().Listen; got == "" {
		t.Fatal("listener not enabled")
	}
	// The listener is set; the codex image is missing: offer to build it.
	m.modal = nil
	m.form.setFocus(lfName)
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "The codex image is not built", "agentctl/codex:local", "build it now")
	press(t, m, "b")
	wantIn(t, m.View(), "Built agentctl/codex:local")
	// After the build the launch goes on: codex in docker needs a stored key.
	if m.form == nil {
		t.Fatalf("form closed; flash %q", m.flash)
	}
	wantIn(t, m.View(), "key")
	st, _ := a.Load()
	if len(st.Agents) != 0 {
		t.Fatal("agent created before the key was given")
	}
}

func TestLaunchImageBuildFailureShowsError(t *testing.T) {
	a := setup(t)
	fakeManaged(t)
	dir := t.TempDir()
	p := filepath.Join(dir, "docker")
	_ = os.WriteFile(p, []byte("#!/bin/sh\ncase \"$1\" in version) echo 27;; image) echo 'No such image' >&2; exit 1;; build) echo 'boom: no network'; exit 1;; *) exit 1;; esac\n"), 0o755)
	t.Setenv("AGENTCTL_DOCKER", p)
	if _, err := a.ConfigSet("control.listen", ":7443"); err != nil {
		t.Fatal(err)
	}
	m := start(t, a)
	press(t, m, "L")
	nameIt(t, m, "dk2")
	m.form.fields[lfKind].setChoice("codex")
	m.form.fields[lfRuntime].setChoice("docker")
	press(t, m, "ctrl+s", "b")
	if m.form == nil || !strings.Contains(m.form.err, "boom: no network") {
		t.Fatalf("form %+v flash %q", m.form, m.flash)
	}
}
