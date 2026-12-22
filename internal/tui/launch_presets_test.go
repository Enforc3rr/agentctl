package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func nameIt(t *testing.T, m *Model, name string) {
	t.Helper()
	m.form.setFocus(lfName)
	m.form.fields[lfName].in.SetValue("")
	typeText(t, m, name)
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
image) if [ -f ` + marker + ` ]; then echo "agentctl $(cat ` + marker + `)"; else echo "Fehler" >&2; exit 1; fi ;;
build) echo "#1 [fetch 1/2] FROM debian"; echo "#2 [harness 2/2] RUN fetch"; echo "#1 DONE 1s"; echo "#2 DONE 2s"
  for a in "$@"; do case "$a" in io.agentctl.dockerfile-sha256=*) echo "${a#*=}" > ` + marker + ` ;; esac; done ;;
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
	m.form.fields[lfAgent].setChoice("Codex (CLI)")
	m.form.fields[lfRuntime].setChoice(runDocker)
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
	// No question about images: it is set up on its own.
	if strings.Contains(m.View(), "build it now") || strings.Contains(m.View(), "agentctl image build") {
		t.Fatal("the user is asked about the image")
	}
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
	m.form.fields[lfAgent].setChoice("Codex (CLI)")
	m.form.fields[lfRuntime].setChoice(runDocker)
	press(t, m, "ctrl+s")
	if m.form == nil || !strings.Contains(m.form.err, "boom: no network") {
		t.Fatalf("form %+v flash %q", m.form, m.flash)
	}
}
