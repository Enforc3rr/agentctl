package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// The grid (plan 0052). Two columns of margin on both sides; a row 0 top bar,
// row 1 rule, a blank row, one header row and its rule, then the body. Both
// panes of a split use the same rows. Text never runs wider than measure;
// nothing is centred (a block may sit in the middle, its text stays left).

const measure = 96 // the widest line of prose, a card or an input

// rule is a hairline inside the side margins.
func (m *Model) rule(w int) string {
	return strings.Repeat(" ", gutter) + hairline(max(0, w-2*gutter))
}

// headRows is how many rows a screen's header takes: a blank row (when the
// terminal is tall enough), the title row and its rule.
func (m *Model) headRows() int {
	if m.height < 30 {
		return 2
	}
	return 3
}

// paneHead is a pane's title row: a bold title, a muted count and a faint
// note at the right edge, in w cells.
func paneHead(title, count, side string, w int) string {
	left := titleStyle.Render(title)
	if count != "" {
		left += "  " + dimStyle.Render(count)
	}
	if side != "" {
		if gap := w - lipgloss.Width(left) - lipgloss.Width(side); gap >= 2 {
			left += strings.Repeat(" ", gap) + faintStyle.Render(side)
		}
	}
	return trunc(left, w)
}

// headLines is the header of a screen that has a title row: [blank,] title, rule.
// The lines carry their own margin (bleed).
func (m *Model) headLines(s Screen) []string {
	var out []string
	if m.height >= 30 {
		out = append(out, "")
	}
	count := ""
	if sm, ok := s.(Summarizer); ok {
		count = sm.Summary(m)
	}
	out = append(out, strings.Repeat(" ", gutter)+paneHead(m.screenTitle(s), count, "", m.width-2*gutter), m.rule(m.width))
	return out
}

// measureW is the width of prose in a pane of w cells.
func measureW(w int) int { return min(w, measure) }
