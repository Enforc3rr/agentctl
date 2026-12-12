package tui

import (
	"os"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// The other tests drive the model directly, so they run without animation.
func TestMain(m *testing.M) {
	os.Setenv("AGENTCTL_NO_ANIMATION", "1")
	os.Exit(m.Run())
}

func animModel() *Model {
	m := New(nil)
	m.SetAnimations(true)
	m.width, m.height = 100, 30
	return m
}

func testModal() *modal {
	return &modal{title: "Delete?", body: []string{"a", "b", "c"}, opts: []option{{"y", "yes", nil}, {"n", "no", nil}}}
}

func tickUntilIdle(t *testing.T, m *Model) int {
	t.Helper()
	for i := 1; i < 100; i++ {
		_, cmd := m.Update(animMsg{})
		if cmd == nil {
			return i
		}
	}
	t.Fatal("animation never settled")
	return 0
}

func TestAnimTickStopsWhenIdle(t *testing.T) {
	m := animModel()
	m.anim.clock = 10 * revealDur // everything startup-related is long done
	m.anim.screenAt = 0
	if _, cmd := m.Update(animMsg{}); cmd != nil {
		t.Fatal("idle animMsg must not reschedule")
	}
	if m.anim.ticking {
		t.Fatal("ticking flag stuck")
	}
}

func TestModalRevealSettles(t *testing.T) {
	m := animModel()
	m.anim.clock = 10 * revealDur
	m.anim.screenAt = 0

	m.modal = testModal()
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if cmd == nil {
		t.Fatal("opening a modal must start the clock")
	}
	first := m.View()
	tickUntilIdle(t, m)
	settled := m.View()
	if first == settled {
		t.Fatal("first frame equals settled frame")
	}
	ref := animModel()
	ref.SetAnimations(false)
	ref.modal = testModal()
	if settled != ref.View() {
		t.Fatalf("settled frame differs from reduced-motion frame:\n%s\n---\n%s", settled, ref.View())
	}
}

func TestReducedMotionIsImmediate(t *testing.T) {
	m := animModel()
	m.SetAnimations(false)
	m.modal = testModal()
	m.setFlash(true, "hello world")
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if cmd != nil {
		t.Fatal("no ticking with animations off")
	}
	v := m.View()
	if !containsAll(v, "Delete?", "[y] yes") {
		t.Fatalf("modal incomplete:\n%s", v)
	}
	if got := New(nil); !got.anim.off {
		t.Fatal("AGENTCTL_NO_ANIMATION=1 must disable animations")
	}
}

func containsAll(s string, subs ...string) bool {
	for _, x := range subs {
		if !contains(s, x) {
			return false
		}
	}
	return true
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestFlashTypewriterAndError(t *testing.T) {
	m := animModel()
	m.setFlash(true, "hello world")
	if v := m.flashView(); contains(v, "hello world") {
		t.Fatal("success flash should start partially typed")
	}
	m.anim.clock = flashFade
	if v := m.flashView(); !contains(v, "hello world") {
		t.Fatal("success flash should be complete when settled")
	}
	m.setFlash(false, "boom")
	if v := m.flashView(); !contains(v, "boom") {
		t.Fatal("error flash must be readable immediately")
	}
}

func TestPulseNeedsSlowTickOnly(t *testing.T) {
	m := animModel()
	m.anim.clock = 10 * flashFade
	m.anim.seenScr = m.screen
	m.st = &model.State{Agents: []*model.Agent{{Name: "a", Status: model.StatusRunning}}}
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if cmd == nil || m.anim.step != slowTick {
		t.Fatalf("running agent should pulse at slow tick, step=%v", m.anim.step)
	}
	m.st = &model.State{}
	m.Update(animMsg{})
	if _, c := m.Update(animMsg{}); c != nil {
		t.Fatal("pulse must stop with no running agents")
	}
}

func TestMixHex(t *testing.T) {
	if got := mixHex("#000000", "#FFFFFF", 0.5); got != "#808080" {
		t.Fatal(got)
	}
}
