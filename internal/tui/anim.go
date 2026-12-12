package tui

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// Animation timing. The clock is virtual: it advances by the tick interval on
// every animMsg, so animations are deterministic and need no wall-clock reads.
const (
	fastTick    = 60 * time.Millisecond  // reveal, typewriter, fades
	slowTick    = 300 * time.Millisecond // pulse only
	revealDur   = 180 * time.Millisecond // modal and form open
	typeDur     = 150 * time.Millisecond // flash typewriter
	flashFade   = 600 * time.Millisecond // success flash bright -> normal
	crumbDur    = 240 * time.Millisecond // screen switch sweep
	pulseStep   = 300 * time.Millisecond // 4 steps = 1.2s cycle
	pulseLevels = 4
)

// animMsg is the animation clock tick. It only runs while something animates.
type animMsg struct{ gen int }

type animState struct {
	off     bool // reduced motion: always render the settled frame
	ticking bool // an animMsg is in flight
	gen     int  // generation of the live tick chain; older ticks are ignored
	clock   time.Duration
	step    time.Duration // interval of the tick in flight

	modalAt, formAt, flashAt, screenAt time.Duration

	// what the last Update saw, to detect openings and switches
	seenModal *modal
	seenForm  *form
	seenScr   screen
}

// reducedMotion reports whether the environment asks for no animation.
func reducedMotion() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("AGENTCTL_NO_ANIMATION"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return os.Getenv("NO_COLOR") != ""
}

// colorProfile is lipgloss's detected profile (a variable so tests can fake it).
var colorProfile = lipgloss.ColorProfile

// SetAnimations turns animations on or off (tests, options).
func (m *Model) SetAnimations(on bool) {
	m.anim.off = !on
	// Orphan any tick in flight so only one chain is ever live.
	m.anim.gen++
	m.anim.ticking = false
}

// progress is how far (0..1) an animation that began at start has run.
func (m *Model) progress(start, dur time.Duration) float64 {
	if m.anim.off || dur <= 0 {
		return 1
	}
	p := float64(m.anim.clock-start) / float64(dur)
	return max(0, min(1, p))
}

// fastActive reports whether a short (60ms) animation is still running.
func (m *Model) fastActive() bool {
	if m.anim.off {
		return false
	}
	a := &m.anim
	if m.modal != nil && m.progress(a.modalAt, revealDur) < 1 {
		return true
	}
	if m.form != nil && m.progress(a.formAt, revealDur) < 1 {
		return true
	}
	if m.flash != "" && m.progress(a.flashAt, m.flashDur()) < 1 {
		return true
	}
	return m.progress(a.screenAt, crumbDur) < 1
}

func (m *Model) flashDur() time.Duration {
	if m.flashOK {
		return flashFade
	}
	return 0
}

// pulseActive reports whether a running agent is on screen.
func (m *Model) pulseActive() bool {
	if m.anim.off || m.st == nil || m.screen != scrAgents {
		return false
	}
	if colorProfile() == termenv.Ascii {
		return false
	}
	for _, a := range m.visibleAgents() {
		if a.Status == model.StatusRunning {
			return true
		}
	}
	return false
}

// track notes openings and screen switches after every Update, and starts the
// clock if an animation needs it.
func (m *Model) track() tea.Cmd {
	a := &m.anim
	if m.modal != a.seenModal {
		a.seenModal = m.modal
		a.modalAt = a.clock
	}
	if m.form != a.seenForm {
		a.seenForm = m.form
		a.formAt = a.clock
	}
	if m.screen != a.seenScr {
		a.seenScr = m.screen
		a.screenAt = a.clock
	}
	if a.off {
		return nil
	}
	var step time.Duration
	switch {
	case m.fastActive():
		step = fastTick
	case m.pulseActive():
		step = slowTick
	default:
		return nil
	}
	if a.ticking {
		// A slow pulse tick must not delay a fast animation: replace it.
		if step >= a.step {
			return nil
		}
		a.gen++
	}
	a.step, a.ticking = step, true
	gen := a.gen
	return tea.Tick(step, func(time.Time) tea.Msg { return animMsg{gen} })
}

// onAnim advances the clock; it returns nil when nothing animates any more.
func (m *Model) onAnim(msg animMsg) tea.Cmd {
	if msg.gen != m.anim.gen {
		return nil // stale chain
	}
	m.anim.ticking = false
	if m.anim.off {
		return nil
	}
	m.anim.clock += m.anim.step
	return m.track()
}

// revealLines shows the top p of the lines (at least one).
func revealLines(s string, p float64) string {
	if p >= 1 {
		return s
	}
	lines := strings.Split(s, "\n")
	n := max(1, int(float64(len(lines))*p+0.5))
	if n >= len(lines) {
		return s
	}
	return strings.Join(lines[:n], "\n")
}

// mixHex blends two #rrggbb colours; t=0 is a, t=1 is b.
func mixHex(a, b string, t float64) string {
	pa, pb := parseHex(a), parseHex(b)
	var out [3]int
	for i := range out {
		out[i] = int(float64(pa[i])*(1-t) + float64(pb[i])*t + 0.5)
	}
	return fmt.Sprintf("#%02X%02X%02X", out[0], out[1], out[2])
}

func parseHex(s string) [3]int {
	var out [3]int
	if len(s) != 7 {
		return out
	}
	for i := range out {
		v, _ := strconv.ParseUint(s[1+2*i:3+2*i], 16, 8)
		out[i] = int(v)
	}
	return out
}

// mixAdaptive blends c towards the contrasting extreme (white on dark
// terminals, black on light ones) by t.
func mixAdaptive(c lipgloss.AdaptiveColor, t float64) lipgloss.AdaptiveColor {
	return lipgloss.AdaptiveColor{Light: mixHex(c.Light, "#000000", t), Dark: mixHex(c.Dark, "#FFFFFF", t)}
}

// fadeAdaptive blends c towards to by t, per light/dark variant.
func fadeAdaptive(c, to lipgloss.AdaptiveColor, t float64) lipgloss.AdaptiveColor {
	return lipgloss.AdaptiveColor{Light: mixHex(c.Light, to.Light, t), Dark: mixHex(c.Dark, to.Dark, t)}
}

// statusStyle is the package statusStyle, with a gentle pulse for running agents.
func (m *Model) statusStyle(s string) lipgloss.Style {
	if s != model.StatusRunning || m.anim.off {
		return statusStyle(s)
	}
	phase := int(m.anim.clock/pulseStep) % pulseLevels
	amt := [pulseLevels]float64{0, 0.3, 0.55, 0.3}[phase]
	return lipgloss.NewStyle().Foreground(mixAdaptive(okColor, amt))
}

// flashView renders the flash line: typewriter in, success flashes fade from
// bright to normal. Errors appear at once.
func (m *Model) flashView() string {
	if !m.flashOK {
		return errStyle.Render(trunc("error: "+m.flash, m.width))
	}
	text := m.flash
	if p := m.progress(m.anim.flashAt, typeDur); p < 1 {
		r := []rune(text)
		text = string(r[:int(float64(len(r))*p+0.5)])
	}
	text = trunc(text, m.width)
	fade := m.progress(m.anim.flashAt, flashFade)
	if fade >= 1 {
		return okStyle.Render(text)
	}
	return lipgloss.NewStyle().Foreground(mixAdaptive(okColor, 0.6*(1-fade))).Render(text)
}

// crumbStyle sweeps the header crumb from accent to dim after a screen switch.
func (m *Model) crumbStyle() lipgloss.Style {
	p := m.progress(m.anim.screenAt, crumbDur)
	if p >= 1 {
		return dimStyle
	}
	return lipgloss.NewStyle().Foreground(fadeAdaptive(accent, dimColor, p))
}
