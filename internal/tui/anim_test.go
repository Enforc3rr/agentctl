package tui

import (
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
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
	prof := termenv.TrueColor
	if os.Getenv("AGENTCTL_TEST_PROFILE") == "ascii" { // CI runs both
		prof = termenv.Ascii
	}
	colorProfile = func() termenv.Profile { return prof }
	darkBG = func() bool { return true }
	useASCII = func() bool { return false } // the suite asserts Unicode text; TestASCIIGlyphs covers ASCII
	// A stand-in claude first on PATH: the start screen depends on whether the
	// machine has an AI tool, and the suite must not depend on the machine.
	bin, err := os.MkdirTemp("", "ac")
	if err != nil {
		panic(err)
	}
	for _, n := range []string{"claude", "claude.bat"} { // the second is what Windows finds
		if err := os.WriteFile(filepath.Join(bin, n), []byte("exit 1\n"), 0o755); err != nil {
			panic(err)
		}
	}
	os.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	code := m.Run()
	os.RemoveAll(bin)
	os.Exit(code)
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
	trueColor(t)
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
	trueColor(t)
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
	m.track()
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
	if _, cmd := m.Update(struct{}{}); cmd == nil {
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
	m.Update(struct{}{})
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

// ---- fadeANSI forms, clamping, fuzz ----

func TestFadeANSIColonFormsAndClamp(t *testing.T) {
	cases := []struct{ in, want string }{
		{"\x1b[38:2::200:100:50mx", "38;2;100;50;25"},
		{"\x1b[38:2:200:100:50mx", "38;2;100;50;25"},
		{"\x1b[48:2::100:100:100mx", "48;2;50;50;50"},
		{"\x1b[38:5:99mx", "38;5;99"},
		{"\x1b[38;5;99mx", "38;5;99"},
	}
	for _, c := range cases {
		if got := fadeANSI(c.in, 0.5, "#000000"); !strings.Contains(got, c.want) {
			t.Errorf("%q: missing %q in %q", c.in, c.want, got)
		}
	}
	got := fadeANSI("\x1b[38;2;999;300;0mx", 0.5, "#000000")
	if !strings.Contains(got, "38;2;") || strings.Contains(got, ";256") || strings.Contains(got, "999") {
		t.Errorf("components must stay in 0..255: %q", got)
	}
	// an out-of-range value still gives a valid 0..255 triple
	re := regexp.MustCompile(`38;2;(\d+);(\d+);(\d+)`)
	for _, m := range re.FindAllStringSubmatch(got, -1) {
		for _, v := range m[1:] {
			if n, _ := strconv.Atoi(v); n > 255 {
				t.Errorf("component %s > 255 in %q", v, got)
			}
		}
	}
}

var sgrRE = regexp.MustCompile("\x1b\\[[0-9;:]*m")

func FuzzFadeANSI(f *testing.F) {
	for _, s := range []string{"plain", "\x1b[38;2;1;2;3mhi\x1b[0m", "\x1b[38:2::1:2:3m\x1b[48:2:4:5:6mx", "\x1b[38;5;1m\x1b[m", "\x1b[", "\x1b[38;2;999;999;999m", "\x1b[1;2", "\x1b[38:2:::::::m"} {
		f.Add(s, 0.5)
	}
	f.Fuzz(func(t *testing.T, s string, tt float64) {
		if tt != tt { // NaN
			return
		}
		out := fadeANSI(s, tt, "#101010")
		if sgrRE.ReplaceAllString(out, "") != sgrRE.ReplaceAllString(s, "") {
			t.Fatalf("visible text changed:\n in %q\nout %q", s, out)
		}
	})
}

func TestReplacedTickKeepsItsElapsedTime(t *testing.T) {
	fake := time.Unix(1000, 0)
	old := now
	now = func() time.Time { return fake }
	defer func() { now = old }()
	m := animModel()
	m.setFlash(true, "saved")
	m.anim.flashAt = m.anim.clock
	m.anim.clock += toastIn // in the hold
	m.track()               // a wake tick for the end of the hold
	if !m.anim.ticking {
		t.Fatal("expected a wake tick")
	}
	before := m.anim.clock
	fake = fake.Add(900 * time.Millisecond)
	m.modal = testModal() // a fast animation replaces the slow tick
	m.track()
	if got := m.anim.clock - before; got != 900*time.Millisecond {
		t.Fatalf("replaced tick lost its time: clock moved %v, want 900ms", got)
	}
}

// ---- light background, NO_COLOR, ASCII ----

func TestLightBackground(t *testing.T) {
	darkBG = func() bool { return false }
	defer func() { darkBG = func() bool { return true } }()
	if fadeBG() != "#FFFFFF" {
		t.Fatalf("light canvas = %s", fadeBG())
	}
	out := fadeANSI("text", 0, fadeBG())
	if !strings.Contains(out, "38;2;255;255;255") {
		t.Fatalf("a fully faded light frame is the light background: %q", out)
	}
	if half := fadeANSI("text", 0.5, fadeBG()); strings.Contains(half, "230;232;235") || !strings.Contains(half, "136;137;") {
		t.Fatalf("light ink (#111316) at 50%% over white expected, got %q", half)
	}
	m := animModel()
	m.st = running()
	v := stripANSI(m.View())
	if !strings.Contains(v, "Agents") || !strings.Contains(v, "all keys") {
		t.Fatalf("light frame unreadable:\n%s", v)
	}
}

func TestNoColorGivesSettledPlainFrames(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("AGENTCTL_NO_ANIMATION", "")
	m := New(nil)
	m.width, m.height = 100, 30
	m.st = running()
	m.modal = testModal()
	if m.fx() {
		t.Fatal("NO_COLOR must turn the fades off")
	}
	if _, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30}); cmd != nil {
		t.Fatal("no ticks without fades")
	}
	v := m.View()
	if strings.Contains(v, "38;2;") || strings.Contains(v, "48;2;") {
		t.Fatalf("NO_COLOR frame has colour codes: %q", v)
	}
	if !containsAll(v, "Delete?", "Agents") {
		t.Fatalf("unreadable:\n%s", v)
	}
}

func TestASCIIGlyphs(t *testing.T) {
	old := useASCII
	defer func() { useASCII = old }()
	for _, on := range []bool{false, true} {
		useASCII = func() bool { return on }
		m := animModel()
		m.SetAnimations(false)
		m.st = &model.State{Agents: []*model.Agent{
			{ID: "1", Name: "a", Status: model.StatusRunning}, {ID: "2", Name: "b", Status: model.StatusStopped}, {ID: "3", Name: "c", Status: model.StatusExited}}}
		m.modal = testModal()
		v := m.View()
		ascii := true
		for _, r := range v {
			if r > 126 {
				ascii = false
			}
		}
		if ascii == !on {
			t.Fatalf("ascii=%v but the frame is ascii-only=%v:\n%s", on, ascii, v)
		}
		if on {
			for _, want := range []string{"* running", "o stopped", "x exited", "+-", "-+"} {
				if !strings.Contains(v, want) {
					t.Errorf("ASCII frame lacks %q:\n%s", want, v)
				}
			}
		} else if !strings.Contains(v, "● running") || !strings.Contains(v, "╭") {
			t.Errorf("Unicode frame lacks its glyphs:\n%s", v)
		}
	}
	// the triggers
	t.Setenv("AGENTCTL_ASCII", "1")
	if !detectASCII() {
		t.Fatal("AGENTCTL_ASCII=1 must turn ASCII glyphs on")
	}
	t.Setenv("AGENTCTL_ASCII", "")
	colorProfile = func() termenv.Profile { return termenv.Ascii }
	defer func() { colorProfile = func() termenv.Profile { return termenv.TrueColor } }()
	if !detectASCII() {
		t.Fatal("an Ascii colour profile must turn ASCII glyphs on")
	}
}

func TestHelpKeysCloseExceptScrolling(t *testing.T) {
	m := animModel()
	m.SetAnimations(false)
	for _, k := range []string{"j", "k", "x", "enter"} {
		m.help = true
		m.Update(key(k))
		if m.help {
			t.Errorf("%q must close help", k)
		}
	}
	m.help = true
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if !m.help {
		t.Error("down scrolls, it must not close help")
	}
}

// trueColor makes the test run with a truecolor profile whatever the suite's.
func trueColor(t *testing.T) {
	old := colorProfile
	colorProfile = func() termenv.Profile { return termenv.TrueColor }
	t.Cleanup(func() { colorProfile = old })
}

// Without any AI tool on the machine the start screen offers to set one up.
func TestStartScreenWithoutAnAIOffersSetup(t *testing.T) {
	a := setup(t)
	t.Setenv("PATH", t.TempDir())
	for _, k := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY"} {
		t.Setenv(k, "")
	}
	wantIn(t, start(t, a).View(), "Set up the assistant")
}
