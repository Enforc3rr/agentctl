package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// discFake finds accounts on the "machine". What it does is set per test.
type discFake struct{ editFake }

var (
	discMu    sync.Mutex
	discBlock chan struct{} // when set, Discover waits for it
	discFound []module.ConnectCandidate
	discEmpty string
)

func init() { module.Register(discFake{}) }

func (discFake) Info() module.Info {
	in := editFake{}.Info()
	in.Name, in.Description = "zzzdisc", "module that looks for accounts"
	in.Config = []module.Field{{Name: "accounts", Type: "list", Description: "accounts"}}
	return in
}
func (discFake) ConnectionField() string { return "account" }
func (discFake) Connections(env *module.Env) ([]module.Connection, error) {
	return nil, nil
}
func (discFake) Discover(env *module.Env) (*module.ConnectStep, error) {
	discMu.Lock()
	block, found, empty := discBlock, discFound, discEmpty
	discMu.Unlock()
	if block != nil {
		<-block
	}
	return &module.ConnectStep{Title: "Connect", Empty: empty, Candidates: found}, nil
}
func (discFake) Connect(env *module.Env, picks map[string]string, manual map[string]any, consent []string) (*module.ConfigPatch, error) {
	return nil, &module.FixError{Problem: "Your test sign-in has expired, so the cloud refused it.", Command: []string{"testlogin", "now"}}
}
func (discFake) Disconnect(_ *module.Env, name string) (*module.ConfigPatch, error) {
	return &module.ConfigPatch{Key: "accounts", Remove: []string{name}}, nil
}

func setDisc(block chan struct{}, empty string, found ...module.ConnectCandidate) {
	discMu.Lock()
	discBlock, discEmpty, discFound = block, empty, found
	discMu.Unlock()
}

func discCand(id string) module.ConnectCandidate {
	return module.ConnectCandidate{ID: id, Name: id, Target: id + "-project", Identity: id + "@example.com", Source: "your testtool, configuration " + id, Consent: true}
}

func within(t *testing.T, what string, d time.Duration, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s took longer than %s: a module's Discover blocked the screen", what, d)
	}
}

func TestSlowDiscoverNeverDelaysAFrameOrAKey(t *testing.T) {
	t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
	block := make(chan struct{})
	setDisc(block, "", discCand("a"))
	t.Cleanup(func() { setDisc(nil, "") })
	a := setup(t)
	m := New(a) // no refresh has run: nothing is known yet
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	drain(t, m, loadCmd(a))
	within(t, "the first frame", time.Second, func() { _ = m.View() })
	within(t, "ctrl+g", time.Second, func() { _, _ = m.Update(key("ctrl+g")) })
	within(t, "the store frame", time.Second, func() { _ = m.View() })
	for _, k := range []string{"down", "up", " ", " ", "right", "left", "r"} {
		within(t, "key "+k, time.Second, func() { _, _ = m.Update(key(k)) })
	}
	v := m.View()
	if !strings.Contains(v, "looking for accounts") {
		t.Fatalf("the first look should say so quietly:\n%s", v)
	}
	close(block)
}

func TestHeaderSaysPickAnAccountWhenSeveralAreFoundAndNoneSelected(t *testing.T) {
	t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
	setDisc(nil, "", discCand("a"), discCand("b"))
	t.Cleanup(func() { setDisc(nil, "") })
	a := setup(t)
	_ = a.SetModuleEnabled("zzzdisc", true)
	m := start(t, a)
	m.ai().pct = 0
	wantIn(t, m.View(), "zzzdisc", "pick an account")
	wantNotIn(t, m.View(), "● zzzdisc  ")
}

func TestListSaysWhatToDoWhenNoAccountIsFound(t *testing.T) {
	t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
	setDisc(nil, "no test account found on this machine: run `testlogin`, then press r to look again")
	t.Cleanup(func() { setDisc(nil, "") })
	a := setup(t)
	m := start(t, a)
	press(t, m, "ctrl+g")
	v := strings.Join(strings.Fields(strings.ReplaceAll(m.View(), "│", " ")), " ")
	wantIn(t, v, "none found", "`testlogin`", "press r to look again")
	wantNotIn(t, v, "Settings › Modules")
}

func TestChoosingAccountWhoseSignInFailsShowsTheSentenceAndTheFix(t *testing.T) {
	t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
	setDisc(nil, "", discCand("a"))
	t.Cleanup(func() { setDisc(nil, "") })
	a := setup(t)
	_ = os.Setenv("X", "") // keep the env tidy
	m := start(t, a)
	press(t, m, "ctrl+g")
	st := m.ai().store
	for i, r := range st.rows {
		if r.Name == "zzzdisc" {
			st.cur = i
		}
	}
	st.reload()
	press(t, m, "right")
	wantIn(t, m.View(), "enter connects it: it signs in with your testtool")
	press(t, m, "enter")
	v := m.View()
	wantIn(t, v, "Your test sign-in has expired", "testlogin now")
	wantNotIn(t, v, "exit code", "failed (")
	_ = errors.New
}

func TestWarningsCardHasItsKeysInsideAndAcceptsYAndN(t *testing.T) {
	fp := planFP()
	fp.plan = accountPlan()
	fp.plan.Warnings = []string{"role x: roles/viewer: sensitive: viewer roles can read data as well as metadata"}
	m := toReview(t, fp, 220, 60)
	press(t, m, "ctrl+s")
	if m.aiCard.phase != rvAccept {
		t.Fatalf("phase %v", m.aiCard.phase)
	}
	wantIn(t, m.View(), "Accept these warnings", "enter", "yes, create everything", "esc", "no, back to the review", "y / n also work")
	press(t, m, "n")
	if m.aiCard.phase != rvReview {
		t.Fatalf("n: phase %v", m.aiCard.phase)
	}
}

func TestSignInFixScreenTellsWhatWasLeft(t *testing.T) {
	fp := planFP()
	fp.plan = accountPlan()
	res := &app.PlanResult{Agent: "vm-monitor", Created: []string{"Connect AWS prod"}, Failed: fp.plan.Steps[0], Err: errors.New("x"),
		Issue: &app.SetupIssue{StepID: "account:gcp", Fix: &app.FixIssue{Problem: "gcloud could not sign in with configuration default.", Command: []string{"gcloud", "auth", "login"}}}}
	m := finishWith(t, fp, res)
	v := strings.Join(strings.Fields(strings.ReplaceAll(m.View(), "│", " ")), " ")
	wantIn(t, v, "gcloud could not sign in with configuration default.")
	if strings.Contains(v, "Nothing was created") {
		t.Fatalf("an account was already connected:\n%s", v)
	}
	wantIn(t, v, "Already done and kept: Connect AWS prod")
}
