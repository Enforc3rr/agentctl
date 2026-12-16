package tui

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// Motion. One easing curve (the website's cubic-bezier(.2,.8,.2,1)), short
// durations, 30 fps, and no ticks at all while nothing moves (the breathing
// dot of a running agent aside). The clock is virtual: it advances by the tick
// interval on every animMsg, so animations are deterministic and need no
// wall-clock reads. Input is never delayed: every animation is a function of
// the clock and of state the keys already changed.
const (
	frameTick    = 33 * time.Millisecond  // 30 fps while something moves
	breatheTick  = 100 * time.Millisecond // the running dot
	breathePerio = 2400 * time.Millisecond
	breatheDepth = 0.55                   // how far the dot sinks toward the background
	startBarDur  = 300 * time.Millisecond // startup: the top bar fades in first
	enterDur     = 350 * time.Millisecond // each row of a screen enter
	enterStagger = 30 * time.Millisecond  // between rows
	enterRows    = 12                     // rows that stagger; later rows start with row 12
	tabDur       = 380 * time.Millisecond // the tab pill slide
	selDur       = 200 * time.Millisecond // selection bar cross-fade
	cardDur      = 320 * time.Millisecond // card open (and the backdrop dim)
	closeDur     = 160 * time.Millisecond // card close
	cardDim      = 0.25                   // opacity of the content behind a card
	toastIn      = 250 * time.Millisecond
	toastHold    = 4 * time.Second
	toastOut     = 500 * time.Millisecond
)

// animMsg is the animation clock tick. It only runs while something animates.
type animMsg struct{ gen int }

// selAnim remembers the last cursor of a table to fade the bars.
type selAnim struct {
	cur, from int
	at        time.Duration
}

type animState struct {
	off     bool // reduced motion: always render the settled frame
	ticking bool // an animMsg is in flight
	gen     int  // generation of the live tick chain; older ticks are ignored
	clock   time.Duration
	step    time.Duration // interval of the tick in flight

	enterAt  time.Duration // screen enter (and startup)
	enterTB  bool          // the enter includes the top bar (startup)
	closeAt  time.Duration // a card closed (its last picture fades out)
	lastCard string        // the card as last drawn, for the close fade
	tabAt    time.Duration
	tabFrom  int
	cardAt   time.Duration
	flashAt  time.Duration

	sels map[string]*selAnim

	// what the last Update saw, to detect openings and switches
	seenCard any
	seenScr  screen
	seenTab  int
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

// darkBG reports a dark terminal background (a variable for tests).
var darkBG = lipgloss.HasDarkBackground

// SetAnimations turns animations on or off (tests, options).
func (m *Model) SetAnimations(on bool) {
	m.anim.off = !on
	// Orphan any tick in flight so only one chain is ever live.
	m.anim.gen++
	m.anim.ticking = false
}

// fx reports whether fades and slides play. They need truecolor; on 256-colour
// and ASCII terminals, with AGENTCTL_NO_ANIMATION or with tui.animations off,
// every frame is the settled one (the spinner keeps spinning).
func (m *Model) fx() bool {
	if m.anim.off || colorProfile() != termenv.TrueColor {
		return false
	}
	if m.app != nil && m.app.WS != nil && !m.app.WS.Config.TUI.AnimationsOn() {
		return false
	}
	return true
}

// progress is how far (0..1) an animation that began at start has run.
func (m *Model) progress(start, dur time.Duration) float64 {
	if !m.fx() || dur <= 0 {
		return 1
	}
	p := float64(m.anim.clock-start) / float64(dur)
	return max(0, min(1, p))
}

// ease is cubic-bezier(.2,.8,.2,1): p is the time fraction, the result the
// eased progress. x(s) is solved for s with Newton steps (bisection as a
// fallback), then y(s) is returned.
func ease(p float64) float64 {
	if p <= 0 {
		return 0
	}
	if p >= 1 {
		return 1
	}
	const x1, y1, x2, y2 = 0.2, 0.8, 0.2, 1.0
	bez := func(a, b, s float64) float64 {
		u := 1 - s
		return 3*u*u*s*a + 3*u*s*s*b + s*s*s
	}
	dbez := func(a, b, s float64) float64 {
		u := 1 - s
		return 3*u*u*a + 6*u*s*(b-a) + 3*s*s*(1-b)
	}
	s := p
	for i := 0; i < 8; i++ {
		x := bez(x1, x2, s) - p
		if math.Abs(x) < 1e-7 {
			return bez(y1, y2, s)
		}
		d := dbez(x1, x2, s)
		if math.Abs(d) < 1e-6 {
			break
		}
		s -= x / d
	}
	lo, hi := 0.0, 1.0
	s = p
	for i := 0; i < 40; i++ {
		x := bez(x1, x2, s)
		if math.Abs(x-p) < 1e-7 {
			break
		}
		if x < p {
			lo = s
		} else {
			hi = s
		}
		s = (lo + hi) / 2
	}
	return bez(y1, y2, s)
}

// easedP is ease(progress).
func (m *Model) easedP(start, dur time.Duration) float64 { return ease(m.progress(start, dur)) }

// ---- colour maths ----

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

// resolve is the hex of an adaptive colour for the terminal's background.
func resolve(c lipgloss.AdaptiveColor) string {
	if darkBG() {
		return c.Dark
	}
	return c.Light
}

// fadeANSI rewrites a rendered string so it looks t (0..1) opaque over the
// terminal background bg (#rrggbb): every truecolor foreground is blended
// toward bg, text with no colour set gets the ink token (blended too), and
// every truecolor background is blended toward bg. 256-colour and basic
// colours cannot be blended and pass through. t >= 1 returns s unchanged.
func fadeANSI(s string, t float64, bg string) string {
	if t >= 1 {
		return s
	}
	t = max(0, t)
	inkSeq := "\x1b[38;2;" + rgbParams(mixHex(bg, resolve(ink), t)) + "m"
	var out strings.Builder
	out.Grow(len(s) + 32)
	out.WriteString(inkSeq)
	for i := 0; i < len(s); {
		if s[i] != 0x1b || i+1 >= len(s) || s[i+1] != '[' {
			out.WriteByte(s[i])
			i++
			continue
		}
		j := i + 2
		for j < len(s) && (s[j] == ';' || s[j] == ':' || (s[j] >= '0' && s[j] <= '9')) {
			j++
		}
		if j >= len(s) || s[j] != 'm' { // not an SGR: copy the sequence
			k := j
			for k < len(s) && !(s[k] >= 0x40 && s[k] <= 0x7e) {
				k++
			}
			if k < len(s) {
				k++
			}
			out.WriteString(s[i:k])
			i = k
			continue
		}
		out.WriteString(fadeSGR(s[i+2:j], t, bg, inkSeq))
		i = j + 1
	}
	return out.String()
}

func rgbParams(hex string) string {
	c := parseHex(hex)
	return fmt.Sprintf("%d;%d;%d", c[0], c[1], c[2])
}

// fadeSGR rewrites the parameters of one SGR sequence.
func fadeSGR(params string, t float64, bg, inkSeq string) string {
	if params == "" {
		return "\x1b[0m" + inkSeq
	}
	parts := strings.Split(params, ";")
	var sb strings.Builder
	var keep []string
	flush := func() {
		if len(keep) > 0 {
			sb.WriteString("\x1b[" + strings.Join(keep, ";") + "m")
			keep = nil
		}
	}
	for i := 0; i < len(parts); i++ {
		p := parts[i]
		switch {
		case (p == "38" || p == "48") && i+4 < len(parts) && parts[i+1] == "2":
			hex := fmt.Sprintf("#%02X%02X%02X", atoi(parts[i+2]), atoi(parts[i+3]), atoi(parts[i+4]))
			keep = append(keep, p, "2")
			keep = append(keep, strings.Split(rgbParams(mixHex(bg, hex, t)), ";")...)
			i += 4
		case (p == "38" || p == "48") && i+2 < len(parts) && parts[i+1] == "5":
			keep = append(keep, p, "5", parts[i+2])
			i += 2
		case p == "0" || p == "00":
			flush()
			sb.WriteString("\x1b[0m" + inkSeq) // a reset: default text is ink again
		case p == "39":
			keep = append(keep, "38", "2")
			keep = append(keep, strings.Split(rgbParams(mixHex(bg, resolve(ink), t)), ";")...)
		default:
			keep = append(keep, p)
		}
	}
	flush()
	return sb.String()
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

// fadeBG is the background to fade toward (the terminal's, assumed).
func fadeBG() string { return resolve(canvas) }

// ---- selection bars ----

// noteSel records the cursor of table id; a change starts the bar fade.
func (m *Model) noteSel(id string, sel int) *selAnim {
	if m.anim.sels == nil {
		m.anim.sels = map[string]*selAnim{}
	}
	s := m.anim.sels[id]
	if s == nil {
		s = &selAnim{cur: sel, from: -1, at: -selDur}
		m.anim.sels[id] = s
	}
	if s.cur != sel {
		s.from, s.cur, s.at = s.cur, sel, m.anim.clock
	}
	return s
}

// selAlpha is how opaque the bar of row idx is (0..1) at the current clock.
func (m *Model) selAlpha(s *selAnim, idx int) float64 {
	p := m.easedP(s.at, selDur)
	switch idx {
	case s.cur:
		return p
	case s.from:
		return 1 - p
	}
	return 0
}

// barBG is the background of a bar with opacity a, or false for none.
func barBG(a float64) (lipgloss.TerminalColor, bool) {
	switch {
	case a <= 0.01:
		return nil, false
	case a >= 0.99:
		return selBg, true
	}
	return lipgloss.Color(mixHex(resolve(canvas), resolve(selBg), a)), true
}

// ---- breathing dot ----

// breathe is 0..1 on a sine period: 0 is the full colour, 1 the deepest sink.
func (m *Model) breathe() float64 {
	if !m.fx() {
		return 0
	}
	ph := float64(m.anim.clock%breathePerio) / float64(breathePerio)
	return (1 - math.Cos(2*math.Pi*ph)) / 2
}

// dotStyle is the style of the status glyph: a running agent's dot breathes.
func (m *Model) dotStyle(status string) lipgloss.Style {
	st := statusStyle(status)
	if status != model.StatusRunning || !m.fx() {
		return st
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(mixHex(resolve(okColor), resolve(canvas), breatheDepth*m.breathe())))
}

// runningVisible reports whether a running agent is on screen.
func (m *Model) runningVisible() bool {
	if m.st == nil || (m.screen != scrAgents && m.screen != scrDetail) {
		return false
	}
	if m.screen == scrDetail {
		a := m.detailAgent()
		return a != nil && a.Status == model.StatusRunning
	}
	for _, a := range m.visibleAgents() {
		if a.Status == model.StatusRunning {
			return true
		}
	}
	return false
}

// ---- status line ----

// toastAlpha is the opacity of the success line, and whether it is shown.
func (m *Model) toastAlpha() (float64, bool) {
	if m.flash == "" {
		return 0, false
	}
	if !m.flashOK || !m.fx() {
		return 1, true
	}
	d := m.anim.clock - m.anim.flashAt
	switch {
	case d < toastIn:
		return ease(float64(d) / float64(toastIn)), true
	case d < toastIn+toastHold:
		return 1, true
	case d < toastIn+toastHold+toastOut:
		return 1 - ease(float64(d-toastIn-toastHold)/float64(toastOut)), true
	}
	return 0, false
}

// ---- clock ----

// moving reports whether a 30 fps animation is running.
func (m *Model) moving() bool {
	if !m.fx() {
		return false
	}
	a := &m.anim
	if a.clock-a.enterAt < m.enterTotal() {
		return true
	}
	if a.clock-a.tabAt < tabDur {
		return true
	}
	if m.cardID() != nil && a.clock-a.cardAt < cardDur {
		return true
	}
	if a.lastCard != "" && a.clock-a.closeAt < closeDur {
		return true
	}
	for _, s := range a.sels {
		if a.clock-s.at < selDur {
			return true
		}
	}
	if m.flash != "" && m.flashOK {
		d := a.clock - a.flashAt
		if d < toastIn || (d >= toastIn+toastHold && d < toastIn+toastHold+toastOut) {
			return true
		}
	}
	return false
}

// enterTotal is how long the staggered screen enter runs.
func (m *Model) enterTotal() time.Duration {
	d := enterDur + enterRows*enterStagger
	if m.anim.enterTB {
		d += startBarDur
	}
	return d
}

// rowDelay is when row i of a screen enter starts, after the clock origin.
func (m *Model) rowDelay(i int) time.Duration {
	d := time.Duration(min(i, enterRows)) * enterStagger
	if m.anim.enterTB {
		d += startBarDur
	}
	return d
}

// cardID identifies the open card (modal, form, help, palette), or nil.
func (m *Model) cardID() any {
	switch {
	case m.modal != nil:
		return m.modal
	case m.form != nil:
		return m.form
	case m.help:
		return "help"
	case m.screen == scrPalette:
		return "palette"
	}
	return nil
}

// track notes openings and screen switches after every Update, and starts the
// clock if an animation needs it.
func (m *Model) track() tea.Cmd {
	a := &m.anim
	if id := m.cardID(); id != a.seenCard {
		if id == nil && a.seenCard != nil {
			a.closeAt = a.clock
		}
		a.seenCard = id
		if id != nil {
			a.cardAt = a.clock
		}
	}
	if m.cardID() == nil && a.lastCard != "" && a.clock-a.closeAt >= closeDur {
		a.lastCard = ""
	}
	if m.screen != a.seenScr {
		old := a.seenScr
		a.seenScr = m.screen
		if old != scrPalette && m.screen != scrPalette {
			a.enterAt, a.enterTB = a.clock, false
			a.sels = nil
		}
	}
	if tab := m.tabIndex(); tab != a.seenTab {
		a.tabFrom, a.seenTab, a.tabAt = a.seenTab, tab, a.clock
	}
	if m.flash != "" && m.flashOK && m.fx() {
		if _, shown := m.toastAlpha(); !shown {
			m.flash = ""
		}
	}
	if !m.fx() {
		return nil
	}
	var step time.Duration
	switch {
	case m.moving():
		step = frameTick
	case m.runningVisible():
		step = breatheTick
	case m.flash != "" && m.flashOK && a.clock-a.flashAt < toastIn+toastHold:
		step = toastIn + toastHold - (a.clock - a.flashAt) // wake when the hold ends
	default:
		return nil
	}
	if a.ticking {
		// A slower tick must not delay a faster animation: replace it.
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
	if !m.fx() {
		return nil
	}
	m.anim.clock += m.anim.step
	return m.track()
}
