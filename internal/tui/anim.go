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

	splitAt      time.Duration // the first agent appeared: the list comes in beside the assistant
	splitOn      bool
	seenAgents   int
	seenAgentsOK bool
	enterAt      time.Duration     // screen enter (and startup)
	enterTB      bool              // the enter includes the top bar (startup)
	closeAt      time.Duration     // a card closed (its last picture fades out)
	lastCard     string            // the card as last drawn, for the close fade
	schedAt      time.Time         // when the tick in flight was scheduled
	rowMemo      map[string]string // table rows at rest, by content
	dimMemo      map[string]string // the settled dim of backdrop lines
	tabAt        time.Duration
	tabFrom      int
	cardAt       time.Duration
	flashAt      time.Duration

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

// now is the wall clock, only used to keep the time a replaced tick had waited.
var now = time.Now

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
// every truecolor background is blended toward bg. Both the `38;2;r;g;b` and
// the colon forms (`38:2::r:g:b`, `38:2:r:g:b`) are handled, components are
// clamped to 0..255. 256-colour and basic colours cannot be blended and pass
// through. t >= 1 returns s unchanged. One pass, one builder.
func fadeANSI(s string, t float64, bg string) string {
	if t >= 1 {
		return s
	}
	t = max(0, t)
	f := fader{t: t, bg: parseHex(bg), ink: parseHex(resolve(ink))}
	f.b.Grow(len(s) + len(s)/3 + 64)
	f.fg(38, f.ink)
	f.end()
	f.inkSeq = f.b.String() // "\x1b[38;2;r;g;bm" for resets
	for i := 0; i < len(s); {
		if s[i] != 0x1b || i+1 >= len(s) || s[i+1] != '[' {
			f.b.WriteByte(s[i])
			i++
			continue
		}
		j := i + 2
		for j < len(s) && (s[j] == ';' || s[j] == ':' || (s[j] >= '0' && s[j] <= '9')) {
			j++
		}
		if j >= len(s) || s[j] != 'm' { // not an SGR: keep the escape byte, go on
			f.b.WriteByte(s[i])
			i++
			continue
		}
		f.sgr(s[i+2 : j])
		i = j + 1
	}
	return f.b.String()
}

type fader struct {
	b      strings.Builder
	t      float64
	bg     [3]int
	ink    [3]int
	inkSeq string
	open   bool // inside an escape sequence being written
}

// param starts or continues the current escape sequence.
func (f *fader) param() {
	if f.open {
		f.b.WriteByte(';')
	} else {
		f.b.WriteString("\x1b[")
		f.open = true
	}
}

func (f *fader) end() {
	if f.open {
		f.b.WriteByte('m')
		f.open = false
	}
}

func (f *fader) num(n int) {
	var buf [20]byte
	f.b.Write(strconv.AppendInt(buf[:0], int64(n), 10))
}

// fg writes `38;2;r;g;b` (or 48/58) with c blended toward the background.
func (f *fader) fg(kind int, c [3]int) {
	f.param()
	f.num(kind)
	f.b.WriteString(";2")
	for i := 0; i < 3; i++ {
		v := float64(f.bg[i])*(1-f.t) + float64(c[i])*f.t + 0.5
		f.b.WriteByte(';')
		f.num(int(max(0, min(255, v))))
	}
}

// sgrField reads the next number of p from k up to a ';' or ':'; it returns the
// value (empty = 0, clamped), the separator (0 at the end) and the new k.
func sgrField(p string, k int) (n int, sep byte, next int) {
	for k < len(p) && p[k] != ';' && p[k] != ':' {
		if n < 100000 && p[k] >= '0' && p[k] <= '9' {
			n = n*10 + int(p[k]-'0')
		}
		k++
	}
	if k < len(p) {
		return n, p[k], k + 1
	}
	return n, 0, k
}

// sgr rewrites the parameters of one SGR sequence, in place.
func (f *fader) sgr(p string) {
	if p == "" {
		f.b.WriteString("\x1b[0m")
		f.b.WriteString(f.inkSeq)
		return
	}
	for k := 0; k <= len(p); {
		n, sep, nk := sgrField(p, k)
		k = nk
		switch {
		case n == 38 || n == 48 || n == 58:
			mode, sep2, nk2 := 0, byte(0), k
			if sep != 0 {
				mode, sep2, nk2 = sgrField(p, k)
			}
			k = nk2
			switch {
			case mode == 2 && sep == ':':
				// 38:2:r:g:b or 38:2::r:g:b (a colour-space id first)
				var v [4]int
				cnt := 0
				for sep2 == ':' && cnt < 4 {
					v[cnt], sep2, k = sgrField(p, k)
					cnt++
				}
				var c [3]int
				if cnt >= 3 {
					c = [3]int{v[cnt-3], v[cnt-2], v[cnt-1]}
				}
				f.fg(n, c)
				for sep2 == ':' { // skip any further sub-parameters
					_, sep2, k = sgrField(p, k)
				}
			case mode == 2:
				var c [3]int
				for i := 0; i < 3 && k <= len(p); i++ {
					c[i], sep2, k = sgrField(p, k)
				}
				f.fg(n, c)
			case mode == 5:
				var idx int
				idx, sep2, k = sgrField(p, k)
				f.param()
				f.num(n)
				f.b.WriteString(";5;")
				f.num(idx)
			default:
				f.param()
				f.num(n)
				if sep != 0 {
					f.param()
					f.num(mode)
				}
			}
			sep = sep2
		case n == 0:
			f.end()
			f.b.WriteString("\x1b[0m")
			f.b.WriteString(f.inkSeq) // a reset: default text is ink again
		case n == 39:
			f.fg(38, f.ink)
		default:
			f.param()
			f.num(n)
		}
		if sep == 0 {
			break
		}
	}
	f.end()
}

// fadeBG is the background to fade toward (the terminal's, assumed).
func fadeBG() string { return resolve(canvas) }

// ---- selection bars ----

// noteSel records the cursor of table id; a change starts the bar fade. It
// runs from track (after Update), never from View.
func (m *Model) noteSel(id string, sel int) {
	if m.anim.sels == nil {
		m.anim.sels = map[string]*selAnim{}
	}
	s := m.anim.sels[id]
	if s == nil {
		m.anim.sels[id] = &selAnim{cur: sel, from: -1, at: -selDur}
		return
	}
	if s.cur != sel {
		s.from, s.cur, s.at = s.cur, sel, m.anim.clock
	}
}

// noteCursors records the cursors of the tables of the current screen.
func (m *Model) noteCursors() {
	id, pos := m.cursorOf()
	if id != "" {
		m.noteSel(id, pos)
	}
}

// cursorOf is the id (as given to table or selRow) and cursor of the current
// screen's list, or "".
func (m *Model) cursorOf() (string, int) {
	switch m.screen {
	case scrAgents:
		return "agents", m.cursor
	case scrRoles:
		return "roles", m.roles.cursor
	case scrDetail:
		if p := m.detail.picker; p != nil {
			return "picker", p.cursor
		}
		return "detail", m.detail.cursor
	case scrCatalog:
		if m.cat.stage == 0 {
			return "catalog-modules", m.cat.modCursor
		}
		return "catalog", m.cat.cursor
	case scrSettings:
		return "settings", setState(m).cursor
	case scrSetModules:
		return "settings-modules", modState(m).cursor
	case scrSetProviders:
		return "settings-providers", provState(m).cursor
	case scrChecklist:
		return "checklist", wizState(m).cursor
	case scrPalette:
		return "palette", paletteOf(m).cursor
	}
	if ls, ok := screens[m.screen].(*listScreen); ok {
		return string(m.screen), ls.st(m).cursor
	}
	return "", 0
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
	if m.rbFlashing() || m.aiMoving() {
		return true
	}
	if a.splitOn && a.clock-a.splitAt < enterDur {
		return true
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
	case m.aiCardShown():
		return m.aiCard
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
	if m.st != nil {
		n := len(m.st.Agents)
		if a.seenAgentsOK && a.seenAgents == 0 && n > 0 {
			a.splitAt, a.splitOn = a.clock, true
		}
		a.seenAgents, a.seenAgentsOK = n, true
	}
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
	if m.fx() && m.cardID() != nil {
		a.lastCard = m.cardString() // for the close fade
	}
	if m.screen != a.seenScr {
		old := a.seenScr
		a.seenScr = m.screen
		if old != scrPalette && m.screen != scrPalette {
			a.enterAt, a.enterTB = a.clock, false
			a.sels = nil
		}
	}
	if m.fx() {
		m.noteCursors()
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
		// The replaced tick had already waited a while: keep that time.
		a.clock += min(a.step, max(0, now().Sub(a.schedAt)))
		a.gen++
	}
	a.step, a.ticking, a.schedAt = step, true, now()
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

// splitFade is how far the list has come in (0 to 1) after the first agent
// appeared and the assistant, which had the whole screen, made room for it.
func (m *Model) splitFade() float64 {
	a := &m.anim
	if !a.splitOn {
		return 1
	}
	t := float64(a.clock-a.splitAt) / float64(enterDur)
	if t >= 1 {
		return 1
	}
	return ease(max(0, t))
}
