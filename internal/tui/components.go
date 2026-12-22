package tui

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Shared components: every screen is built from these, so the look changes in
// one place. See docs/tui.md ("The look").

const (
	gutter = 2
	// bleed marks a body line that already includes its own gutter (a table
	// row with its full-width bar); View adds the gutter to every other line.
	bleed = "\x1d"
	// hintSep and hintKV are the separators inside the string hints() makes.
	// The footer renders the pairs as keycaps and drops what does not fit.
	hintSep = "\x1f"
	hintKV  = "\x1e"
)

// hints builds the footer hints from "key", "label" pairs, most important
// first. The footer shows as many as fit, plus "? all keys".
func hints(pairs ...string) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, pairs[i]+hintKV+pairs[i+1])
	}
	return strings.Join(parts, hintSep)
}

// keycap is a key as a small raised cap: " n ".
func keycap(k string) string { return capStyle.Render(k) }

// hintWidth is the width of one rendered hint.
func hintWidth(key, label string) int { return lipgloss.Width(key) + 2 + 1 + lipgloss.Width(label) }

// fitFooter renders the hints as keycaps within width cells, dropping the
// last hints that do not fit (never cutting one mid-word). With help set,
// "? all keys" is always last and always visible.
func fitFooter(foot string, width int, help bool) string {
	k := fmt.Sprintf("%d|%v|%v|%d|%s", width, help, darkBG(), colorProfile(), foot)
	if out, ok := footMemo[k]; ok {
		return out
	}
	out := fitFooterRaw(foot, width, help)
	if len(footMemo) > 256 {
		footMemo = map[string]string{}
	}
	footMemo[k] = out
	return out
}

// footMemo remembers footers: they change only with the screen.
var footMemo = map[string]string{}

func fitFooterRaw(foot string, width int, help bool) string {
	if !strings.Contains(foot, hintKV) {
		return trunc(foot, width)
	}
	var keys, labels []string
	for _, seg := range strings.Split(foot, hintSep) {
		k, l, _ := strings.Cut(seg, hintKV)
		if k == "?" && help {
			continue // "? all keys" is added below
		}
		keys, labels = append(keys, k), append(labels, l)
	}
	if len(keys) > 5 { // at most five: the first four, and esc last when it ends the list
		if keys[len(keys)-1] == "esc" {
			keys, labels = append(keys[:4:4], "esc"), append(labels[:4:4], labels[len(labels)-1])
		} else {
			keys, labels = keys[:5], labels[:5]
		}
	}
	const gap = 2
	budget := width - gutter
	if help {
		budget -= hintWidth("?", "all keys") + gap
	}
	var parts []string
	used := 0
	for i := range keys {
		w := hintWidth(keys[i], labels[i])
		add := w
		if len(parts) > 0 {
			add += gap
		}
		if used+add > budget {
			break
		}
		used += add
		parts = append(parts, keycap(keys[i])+" "+footerStyle.Render(labels[i]))
	}
	if help {
		parts = append(parts, keycap("?")+" "+footerStyle.Render("all keys"))
	}
	return strings.Repeat(" ", gutter) + strings.Join(parts, strings.Repeat(" ", gap))
}

// hairline is a full-width rule in the line colour.
func hairline(w int) string {
	return lipgloss.NewStyle().Foreground(lineCol).Render(strings.Repeat("─", max(0, w)))
}

// capitalize upper-cases the first letter.
func capitalize(s string) string {
	parts := strings.Split(s, " › ")
	for i, p := range parts {
		r := []rune(p)
		if len(r) > 0 {
			r[0] = unicode.ToUpper(r[0])
		}
		parts[i] = string(r)
	}
	return strings.Join(parts, " › ")
}

// ---- selection bar ----

// renderBar renders one row of width w. The selected row (and a row whose bar
// is fading, alpha a) gets the select background and, when selected, the
// accent edge "▌" in place of two spaces. build draws the cells on top of the
// base style (which carries the bar background).
func renderBar(w int, selected bool, a float64, build func(base lipgloss.Style) string) string {
	base := inkStyle
	bg, bar := barBG(a)
	prefix := "  "
	if bar {
		base = base.Background(bg)
		prefix = base.Render("  ")
	}
	if selected {
		edge := lipgloss.NewStyle().Foreground(accent)
		if bar {
			edge = edge.Background(bg)
		}
		prefix = edge.Render("▌") + base.Render(" ")
	}
	body := build(base)
	n := lipgloss.Width(prefix) + lipgloss.Width(body)
	if n > w {
		body = ansi.Truncate(body, max(0, w-lipgloss.Width(prefix)), "")
		n = lipgloss.Width(prefix) + lipgloss.Width(body)
	}
	fill := ""
	if n < w {
		fill = base.Render(strings.Repeat(" ", w-n))
	}
	return prefix + body + fill
}

// selRow is renderBar for the table or list id, with the bar fade of the
// current clock.
func (m *Model) selRow(id string, idx, cur int, w int, build func(base lipgloss.Style) string) string {
	if m.inBackdrop { // behind a card: no bar, no edge
		return renderBar(w, false, 0, build)
	}
	a := 0.0
	if idx == cur {
		a = 1
	}
	if s := m.anim.sels[id]; s != nil && s.cur == cur && m.fx() {
		a = m.selAlpha(s, idx)
	}
	return renderBar(w, idx == cur, a, build)
}

// ---- table ----

// tableSpec describes one table. The same renderer draws every table in the
// TUI: faint header, a full-width bar for the selected row, "▌" edge.
type tableSpec struct {
	id      string
	head    []string
	rows    [][]string
	max     []int // column width caps
	sel     int   // selected row, -1 none
	offset  *int  // first visible row (kept so the selection stays visible)
	visible int
	spaced  bool // a blank row between the header and the rows
	// cell renders the padded text of one cell on base; nil uses the default
	// (first column ink, the rest muted).
	cell func(r, c int, text string, base lipgloss.Style) string
}

// table renders the table; the lines carry the bleed marker.
func (m *Model) table(t tableSpec) string {
	right := gutter
	if m.inPane {
		right = 0
	}
	w := m.width - gutter - right // the lines carry their own left margin
	lm := strings.Repeat(" ", gutter)
	cw := colWidths(t.head, t.rows, t.max, w-gutter)
	var b strings.Builder
	var hl strings.Builder
	hl.WriteString("  ")
	for i, h := range t.head {
		hl.WriteString(pad(h, cw[i]) + "  ")
	}
	b.WriteString(bleed + lm + faintStyle.Render(trunc(strings.TrimRight(hl.String(), " "), w)) + "\n")
	if t.spaced {
		b.WriteString(bleed + "\n")
	}
	vis := max(1, t.visible)
	off := 0
	if t.offset != nil {
		off = *t.offset
		if t.sel >= 0 && t.sel < off {
			off = t.sel
		}
		if t.sel >= off+vis {
			off = t.sel - vis + 1
		}
		off = max(0, min(off, max(0, len(t.rows)-vis)))
		*t.offset = off
	}
	for i := off; i < len(t.rows) && i < off+vis; i++ {
		i := i
		if line, ok := m.restingRow(t, i, w, cw); ok {
			b.WriteString(bleed + lm + line + "\n")
			continue
		}
		line := m.selRow(t.id, i, t.sel, w, func(base lipgloss.Style) string {
			var cells []string
			for c := range t.head {
				txt := ""
				if c < len(t.rows[i]) {
					txt = t.rows[i][c]
				}
				txt = pad(txt, cw[c])
				if t.cell != nil {
					cells = append(cells, t.cell(i, c, txt, base))
					continue
				}
				if c == 0 {
					cells = append(cells, base.Render(txt))
				} else {
					cells = append(cells, base.Foreground(muted).Render(txt))
				}
			}
			return strings.Join(cells, base.Render("  "))
		})
		b.WriteString(bleed + lm + line + "\n")
		m.memoRow(t, i, w, cw, line)
	}
	return b.String()
}

// rowKey is the cache key of an unselected row with no bar on it, or "" when
// the row cannot be cached (its bar is showing or fading, or its dot breathes).
func (m *Model) rowKey(t tableSpec, i, w int, cw []int) string {
	if t.id != "agents" || i == t.sel || t.rows[i] == nil { // agents: the cells carry all that styles a row
		return ""
	}
	if s := m.anim.sels[t.id]; s != nil && m.fx() && m.selAlpha(s, i) > 0 {
		return ""
	}
	cells := strings.Join(t.rows[i], "\x00")
	// the column widths are part of the key: a row padded for an older, narrower
	// column must not be reused when another row makes the column wider
	k := fmt.Sprintf("%s|%d|%v|%v|%v|%v|%s", t.id, w, cw, m.inBackdrop, darkBG(), m.fx(), cells)
	if m.fx() && strings.Contains(cells, "running") {
		k += fmt.Sprint("|", m.anim.clock/breatheTick)
	}
	return k
}

// restingRow returns the remembered line of a row at rest, so holding a key
// on a long list renders only the rows that changed.
func (m *Model) restingRow(t tableSpec, i, w int, cw []int) (string, bool) {
	if k := m.rowKey(t, i, w, cw); k != "" {
		line, ok := m.anim.rowMemo[k]
		return line, ok
	}
	return "", false
}

func (m *Model) memoRow(t tableSpec, i, w int, cw []int, line string) {
	k := m.rowKey(t, i, w, cw)
	if k == "" {
		return
	}
	if m.anim.rowMemo == nil || len(m.anim.rowMemo) > 2048 {
		m.anim.rowMemo = map[string]string{}
	}
	m.anim.rowMemo[k] = line
}

// ---- empty state ----

// emptyState is a centred block: a bold line, a muted sentence and a keycap
// action ("n", "new agent").
func (m *Model) emptyState(title, sub, key, action string) string {
	lines := []string{titleStyle.Render(title)}
	if sub != "" {
		// Long hints wrap instead of running off a narrow terminal.
		for _, l := range strings.Split(lipgloss.NewStyle().Width(max(20, min(measure, m.width-2*gutter))).Render(sub), "\n") {
			lines = append(lines, dimStyle.Render(strings.TrimRight(l, " ")))
		}
	}
	if key != "" {
		lines = append(lines, "", keycap(key)+" "+footerStyle.Render(action))
	}
	return "\n" + strings.Join(lines, "\n") + "\n" // left-aligned, as the rest of the screen
}

// centered centres lines in the body, horizontally and a little above the
// middle vertically.
func (m *Model) centered(lines []string) string {
	avail := m.width - gutter
	var out []string
	top := max(0, (m.bodyHeight()-len(lines))/2-1)
	for i := 0; i < top; i++ {
		out = append(out, "")
	}
	for _, l := range lines {
		if l == "" {
			out = append(out, "")
			continue
		}
		out = append(out, strings.Repeat(" ", max(0, (avail-lipgloss.Width(l))/2))+l)
	}
	return strings.Join(out, "\n") + "\n"
}

// ---- cards ----

// cardMaxOuter is the widest a card gets, border included.
const cardMaxOuter = 76

// renderCard draws a card: a rounded border in the line colour, a bold title
// (red for a destructive confirmation), muted subtitle lines, a blank line and
// the content. Its width follows the content, up to the maximum.
func renderCard(termWidth int, title string, danger bool, sub []string, content string) string {
	return renderCardMax(termWidth, cardMaxOuter, title, danger, sub, content)
}

// renderCardMax is renderCard with a wider limit (the help card).
func renderCardMax(termWidth, maxOuter int, title string, danger bool, sub []string, content string) string {
	ts := titleStyle
	if danger {
		ts = ts.Foreground(badCol)
	}
	var head []string
	if title != "" {
		head = append(head, ts.Render(title))
	}
	for _, s := range sub {
		head = append(head, dimStyle.Render(s))
	}
	if len(head) > 0 {
		head = append(head, "")
	}
	all := strings.Join(head, "\n")
	if all != "" {
		all += "\n"
	}
	all += content
	maxInner := max(26, min(maxOuter, termWidth-2)-6)
	inner := 30
	for _, l := range strings.Split(all, "\n") {
		inner = max(inner, lipgloss.Width(l))
	}
	inner = min(inner, maxInner)
	return cardStyle.Width(inner + 4).Render(all)
}

// overlay draws card centred over base (lines of at most width cells), dy
// rows lower than the middle.
func overlay(base []string, card string, width, dy int) []string {
	cl := strings.Split(card, "\n")
	cw := 0
	for _, l := range cl {
		cw = max(cw, lipgloss.Width(l))
	}
	x := max(0, (width-cw)/2)
	y := max(0, (len(base)-len(cl))/2+dy)
	out := append([]string(nil), base...)
	for i, l := range cl {
		r := y + i
		if r >= len(out) {
			break
		}
		left := ansi.Truncate(out[r], x, "")
		if n := lipgloss.Width(left); n < x {
			left += strings.Repeat(" ", x-n)
		}
		right := ""
		if width > x+cw {
			right = ansi.Cut(out[r], x+cw, width)
		}
		out[r] = left + l + right
	}
	return out
}

// ---- status line ----

// statusLine is the line above the footer: busy spinner, success, error.
func (m *Model) statusLine() string {
	g := strings.Repeat(" ", gutter)
	switch {
	case m.busy != "" && m.aiCardShown():
		return "" // the card says it
	case m.busy != "":
		return g + m.spin.View() + " " + dimStyle.Render(trunc(m.busy, m.width-gutter-2))
	case m.flash != "" && m.flashOK:
		a, ok := m.toastAlpha()
		if !ok {
			return ""
		}
		line := g + okStyle.Render("✓") + " " + inkStyle.Render(trunc(m.flash, m.width-gutter-2))
		if a < 1 {
			line = fadeANSI(line, a, fadeBG())
		}
		return line
	case m.flash != "":
		return g + errStyle.Render("✕") + " " + errStyle.Render("error:") + " " + inkStyle.Render(trunc(m.flash, m.width-gutter-9))
	case m.serveErr != "" && m.serveSt.Mode == "off":
		return g + errStyle.Render("✕") + " " + errStyle.Render("error:") + " " + inkStyle.Render(trunc("serve did not start: "+m.serveErr, m.width-gutter-9))
	case m.loadErr != nil:
		return g + errStyle.Render("✕") + " " + errStyle.Render("error:") + " " + inkStyle.Render(trunc(m.loadErr.Error(), m.width-gutter-9))
	}
	return ""
}
