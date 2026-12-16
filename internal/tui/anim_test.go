package tui

import (
	"math"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/termenv"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// The other tests drive the model directly, so they run without animation.
func TestMain(m *testing.M) {
	os.Setenv("AGENTCTL_NO_ANIMATION", "1")
	colorProfile = func() termenv.Profile { return termenv.TrueColor }
	darkBG = func() bool { return true }
	os.Exit(m.Run())
}

// animModel is a model with animations on, settled at a late clock.
func animModel() *Model {
	m := New(nil)
	m.SetAnimations(true)
	m.width, m.height = 100, 30
	m.anim.clock = time.Minute
	m.anim.seenScr, m.anim.seenTab = m.screen, m.tabIndex()
	m.anim.enterAt, m.anim.tabAt, m.anim.cardAt, m.anim.flashAt = 0, 0, 0, 0
	m.anim.enterTB = false
	return m
}

func testModal() *modal {
	return &modal{title: "Delete?", body: []string{"a", "b", "c"}, opts: []option{{"y", "yes", nil}, {"n", "no", nil}}}
}

func running() *model.State {
	return &model.State{Agents: []*model.Agent{{ID: "a1", Name: "a", Kind: "custom", Status: model.StatusRunning}, {ID: "b1", Name: "b", Kind: "custom", Status: model.StatusStopped}}}
}

func tickUntilIdle(t *testing.T, m *Model) int {
	t.Helper()
	for i := 1; i < 400; i++ {
		_, cmd := m.Update(animMsg{gen: m.anim.gen})
		if cmd == nil {
			return i
		}
	}
	t.Fatal("animation never settled")
	return 0
}

func TestEase(t *testing.T) {
	for _, c := range []struct{ p, want float64 }{
		{0, 0}, {0.05, 0.2022}, {0.1, 0.3967}, {0.25, 0.7673}, {0.5, 0.9461}, {0.75, 0.9911}, {1, 1},
	} {
		if got := ease(c.p); math.Abs(got-c.want) > 0.002 {
			t.Errorf("ease(%v) = %.4f, want %.4f", c.p, got, c.want)
		}
	}
	prev := 0.0
	for p := 0.0; p <= 1.0001; p += 0.01 {
		if v := ease(p); v < prev-1e-9 || v > 1+1e-9 {
			t.Fatalf("ease not monotonic in [0,1] at %v: %v after %v", p, v, prev)
		}
		prev = ease(p)
	}
	if ease(-1) != 0 || ease(2) != 1 {
		t.Fatal("ease must clamp")
	}
}

func TestFadeANSI(t *testing.T) {
	src := "\x1b[1;38;2;200;100;50;48;2;100;100;100mhi\x1b[0m plain \x1b[38;5;99mx\x1b[0m"
	if got := fadeANSI(src, 1, "#000000"); got != src {
		t.Fatal("t=1 must return the string unchanged")
	}
	half := fadeANSI(src, 0.5, "#000000")
	for _, want := range []string{"38;2;100;50;25", "48;2;50;50;50", "38;5;99"} {
		if !strings.Contains(half, want) {
			t.Errorf("t=0.5 missing %q in %q", want, half)
		}
	}
	// plain text gets the ink token, faded: ink on dark is #E6E8EB = 230;232;235
	if !strings.HasPrefix(half, "\x1b[38;2;115;116;118m") {
		t.Errorf("default text should start with the faded ink: %q", half)
	}
	if !strings.Contains(half, "\x1b[0m\x1b[38;2;115;116;118m") {
		t.Errorf("a reset must bring the faded ink back: %q", half)
	}
	gone := fadeANSI(src, 0, "#101010")
	if !strings.Contains(gone, "38;2;16;16;16") || !strings.Contains(gone, "48;2;16;16;16") {
		t.Errorf("t=0 should be the background: %q", gone)
	}
	// text is untouched
	if StripForTest(half) != "hi plain x" {
		t.Errorf("text changed: %q", StripForTest(half))
	}
}

// StripForTest removes escape sequences.
func StripForTest(s string) string { return stripANSI(s) }

func TestNoTickWhenIdle(t *testing.T) {
	m := animModel()
	if _, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30}); cmd != nil {
		t.Fatal("an idle model must not schedule a tick")
	}
	if _, cmd := m.Update(animMsg{gen: m.anim.gen}); cmd != nil {
		t.Fatal("idle animMsg must not reschedule")
	}
	if m.anim.ticking {
		t.Fatal("ticking flag stuck")
	}
}

func TestTickOnlyWhileRunningDotVisible(t *testing.T) {
	m := animModel()
	m.st = running()
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if cmd == nil || m.anim.step != breatheTick {
		t.Fatalf("a running agent on screen should breathe at %v, step=%v", breatheTick, m.anim.step)
	}
	m.filter.SetValue("b") // the running agent is filtered out
	m.anim.ticking = false
	m.Update(animMsg{gen: m.anim.gen})
	if _, c := m.Update(animMsg{gen: m.anim.gen}); c != nil {
		t.Fatal("no tick once no running agent is visible")
	}
	m.filter.SetValue("")
	m.screen = scrRoles
	m.anim.seenScr = scrRoles
	m.anim.seenTab = m.tabIndex()
	m.anim.ticking = false
	if _, c := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30}); c != nil {
		t.Fatal("no breathing on a screen without agents")
	}
}

func TestCardOpenAnimatesAndSettles(t *testing.T) {
	m := animModel()
	m.modal = testModal()
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if cmd == nil || m.anim.step != frameTick {
		t.Fatalf("opening a card runs at 30 fps, step=%v", m.anim.step)
	}
	first := m.View()
	n := tickUntilIdle(t, m)
	if want := int(cardDur/frameTick) + 1; n < want-1 || n > want+2 {
		t.Errorf("card animation took %d ticks, want about %d", n, want)
	}
	settled := m.View()
	if first == settled {
		t.Fatal("first frame equals settled frame")
	}
	ref := animModel()
	ref.SetAnimations(false)
	ref.modal = testModal()
	if stripANSI(settled) != stripANSI(ref.View()) {
		t.Fatalf("settled text differs from the reduced-motion frame:\n%s\n---\n%s", stripANSI(settled), stripANSI(ref.View()))
	}
}

func TestReducedMotionIsSettled(t *testing.T) {
	for name, set := range map[string]func(m *Model){
		"off":     func(m *Model) { m.SetAnimations(false) },
		"ansi256": func(m *Model) { colorProfile = func() termenv.Profile { return termenv.ANSI256 } },
		"ascii":   func(m *Model) { colorProfile = func() termenv.Profile { return termenv.Ascii } },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() { colorProfile = func() termenv.Profile { return termenv.TrueColor } }()
			m := animModel()
			set(m)
			m.st = running()
			m.modal = testModal()
			m.setFlash(true, "hello world")
			m.anim.clock, m.anim.cardAt, m.anim.flashAt = 0, 0, 0
			if _, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30}); cmd != nil {
				t.Fatal("no ticking without fades")
			}
			if a, ok := m.toastAlpha(); !ok || a != 1 {
				t.Fatalf("toast must be fully shown at once, got %v %v", a, ok)
			}
			if m.progress(0, cardDur) != 1 {
				t.Fatal("progress must be settled")
			}
			v := m.View()
			if !containsAll(v, "Delete?", "hello world") {
				t.Fatalf("settled frame incomplete:\n%s", v)
			}
			if strings.Contains(v, "38;2;") && name != "off" {
				t.Fatalf("no truecolor escapes are expected on %s: %q", name, v)
			}
		})
	}
	t.Setenv("AGENTCTL_NO_ANIMATION", "1")
	if got := New(nil); !got.anim.off {
		t.Fatal("AGENTCTL_NO_ANIMATION=1 must disable animations")
	}
}

func containsAll(s string, subs ...string) bool {
	s = stripANSI(s)
	for _, x := range subs {
		if !strings.Contains(s, x) {
			return false
		}
	}
	return true
}

func TestInputDuringAnimationAppliesAtOnce(t *testing.T) {
	m := animModel()
	m.st = &model.State{Agents: []*model.Agent{{ID: "1", Name: "a", Status: model.StatusStopped}, {ID: "2", Name: "b", Status: model.StatusStopped}, {ID: "3", Name: "c", Status: model.StatusStopped}}}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.cursor != 1 {
		t.Fatalf("cursor = %d: a key must apply at once", m.cursor)
	}
	// still mid-animation: another key moves again, the old bars re-target
	m.Update(animMsg{gen: m.anim.gen})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.cursor != 2 {
		t.Fatalf("cursor = %d after the second key", m.cursor)
	}
	v := stripANSI(m.View())
	if !strings.Contains(v, "▌ c") {
		t.Fatalf("the edge must be on the new row at once:\n%s", v)
	}
	// a key while a card opens applies too
	m.modal = testModal()
	m.Update(tea.KeyMsg{Type: tea.KeyRight})
	if m.modal.cursor != 1 {
		t.Fatal("modal key ignored during the open animation")
	}
}

func TestSelectionBarFades(t *testing.T) {
	m := animModel()
	m.st = &model.State{Agents: []*model.Agent{{ID: "1", Name: "a", Status: model.StatusStopped}, {ID: "2", Name: "b", Status: model.StatusStopped}}}
	m.View()
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if !m.moving() {
		t.Fatal("a cursor move must animate the bars")
	}
	s := m.anim.sels["agents"]
	if s == nil || s.from != 0 || s.cur != 1 {
		t.Fatalf("sel anim = %+v", s)
	}
	if a := m.selAlpha(s, 1); a != 0 {
		t.Fatalf("new bar starts transparent, got %v", a)
	}
	if a := m.selAlpha(s, 0); a != 1 {
		t.Fatalf("old bar starts opaque, got %v", a)
	}
	m.anim.clock += selDur
	if m.selAlpha(s, 1) != 1 || m.selAlpha(s, 0) != 0 {
		t.Fatal("bars must have swapped after 120ms")
	}
}

func TestToastLifecycle(t *testing.T) {
	m := animModel()
	m.setFlash(true, "saved")
	m.anim.flashAt = m.anim.clock
	if a, _ := m.toastAlpha(); a != 0 {
		t.Fatalf("a toast starts transparent, got %v", a)
	}
	m.anim.clock += toastIn
	if a, _ := m.toastAlpha(); a != 1 {
		t.Fatalf("toast not opaque after the fade-in: %v", a)
	}
	m.anim.clock += toastHold
	if a, ok := m.toastAlpha(); !ok || a < 0.99 {
		t.Fatalf("toast should still be up at the end of the hold: %v %v", a, ok)
	}
	m.anim.clock += toastOut
	if _, ok := m.toastAlpha(); ok {
		t.Fatal("toast must be gone after the fade-out")
	}
	m.track()
	if m.flash != "" {
		t.Fatal("track must clear a finished toast")
	}
	// errors stay
	m.setFlash(false, "boom")
	m.anim.clock += time.Hour
	if _, ok := m.toastAlpha(); !ok {
		t.Fatal("an error stays until the next action")
	}
}

func TestToastWakeTick(t *testing.T) {
	m := animModel()
	m.setFlash(true, "saved")
	m.anim.flashAt = m.anim.clock - toastIn - time.Second
	if cmd := m.track(); cmd == nil || m.anim.step != toastHold-time.Second {
		t.Fatalf("during the hold one tick should wake the clock at its end: %v", m.anim.step)
	}
}

func TestStartupFadeStaggers(t *testing.T) {
	m := animModel()
	m.st = &model.State{Agents: []*model.Agent{{ID: "1", Name: "a", Status: model.StatusStopped}}}
	m.anim.enterAt, m.anim.enterTB = m.anim.clock, true
	if _, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30}); cmd == nil {
		t.Fatal("the startup enter must run the clock")
	}
	first := m.View()
	n := tickUntilIdle(t, m)
	if want := int(m.enterTotal()/frameTick) + 1; n < want-2 || n > want+2 {
		t.Errorf("enter took %d ticks, want about %d", n, want)
	}
	if first == m.View() {
		t.Fatal("first frame equals settled frame")
	}
}

func TestMixHex(t *testing.T) {
	if got := mixHex("#000000", "#FFFFFF", 0.5); got != "#808080" {
		t.Fatal(got)
	}
}

func TestEnvParsing(t *testing.T) {
	for _, c := range []struct {
		anim, noColor string
		want          bool
	}{
		{"1", "", true}, {"true", "", true}, {"YES", "", true}, {"on", "", true},
		{"", "", false}, {"0", "", false}, {"false", "", false}, {"no", "", false}, {"off", "", false},
		{"", "1", true}, {"0", "x", true},
	} {
		t.Setenv("AGENTCTL_NO_ANIMATION", c.anim)
		t.Setenv("NO_COLOR", c.noColor)
		if got := reducedMotion(); got != c.want {
			t.Errorf("anim=%q NO_COLOR=%q: got %v want %v", c.anim, c.noColor, got, c.want)
		}
	}
}

func TestToggleKeepsSingleChain(t *testing.T) {
	m := animModel()
	m.modal = testModal()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	old := m.anim.gen
	m.SetAnimations(false)
	m.SetAnimations(true)
	if _, c := m.Update(animMsg{gen: old}); c != nil {
		t.Fatal("old chain must die after toggle")
	}
}

func TestSlowToFastHandover(t *testing.T) {
	m := animModel()
	m.st = running()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if m.anim.step != breatheTick {
		t.Fatal("expected the breathing chain")
	}
	slowGen := m.anim.gen
	m.modal = testModal()
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if cmd == nil || m.anim.step != frameTick || m.anim.gen == slowGen {
		t.Fatalf("a card must start a fresh fast chain: step=%v gen=%d", m.anim.step, m.anim.gen)
	}
	clock := m.anim.clock
	if _, c := m.Update(animMsg{gen: slowGen}); c != nil || m.anim.clock != clock {
		t.Fatal("stale tick must be ignored")
	}
}

func TestBreathingDot(t *testing.T) {
	m := animModel()
	m.anim.clock = 0
	deep := m.dotStyle(model.StatusRunning).GetForeground()
	m.anim.clock = breathePerio / 2
	low := m.dotStyle(model.StatusRunning).GetForeground()
	if deep == low {
		t.Fatal("the dot must change colour over the period")
	}
	if m.breathe() < 0.99 {
		t.Fatalf("breathe at half period = %v", m.breathe())
	}
	m.anim.clock = breathePerio
	if m.breathe() > 0.01 {
		t.Fatalf("breathe at a full period = %v", m.breathe())
	}
}

func TestCardCloseFadesAndKeyFinishesIt(t *testing.T) {
	m := animModel()
	m.modal = testModal()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	tickUntilIdle(t, m)
	m.View()
	m.modal = nil
	if _, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30}); cmd == nil {
		t.Fatal("closing a card runs a fade-out")
	}
	if !strings.Contains(stripANSI(m.View()), "Delete?") {
		t.Fatal("the card should still be visible at the start of the close")
	}
	n := tickUntilIdle(t, m)
	if want := int(closeDur/frameTick) + 1; n < want-1 || n > want+2 {
		t.Errorf("close took %d ticks, want about %d", n, want)
	}
	if strings.Contains(stripANSI(m.View()), "Delete?") {
		t.Fatal("the card must be gone after the close")
	}
	// a key during the close finishes it at once
	m.modal = testModal()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	tickUntilIdle(t, m)
	m.View()
	m.modal = nil
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if strings.Contains(stripANSI(m.View()), "Delete?") {
		t.Fatal("a key must finish the close at once")
	}
}

func TestMotionDurations(t *testing.T) {
	if enterDur != 350*time.Millisecond || enterStagger != 30*time.Millisecond || enterRows != 12 || tabDur != 380*time.Millisecond ||
		cardDur != 320*time.Millisecond || closeDur != 160*time.Millisecond || selDur != 200*time.Millisecond ||
		toastIn != 250*time.Millisecond || toastOut != 500*time.Millisecond || startBarDur != 300*time.Millisecond {
		t.Fatal("durations changed: update docs/tui.md too")
	}
}
