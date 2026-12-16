package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// Design tokens. Every colour in this package comes from this table (a test
// greps for stray hex literals). Chrome is neutral; colour lives only where it
// means something. The terminal background is never painted: backgrounds are
// used for the selection bar, pills, keycaps and input fields only.
var (
	ink     = lipgloss.AdaptiveColor{Light: "#111316", Dark: "#E6E8EB"} // main text
	muted   = lipgloss.AdaptiveColor{Light: "#5F6168", Dark: "#8E9099"} // secondary text, labels
	faint   = lipgloss.AdaptiveColor{Light: "#9A9CA3", Dark: "#5B5E66"} // column headers, separators, hints
	lineCol = lipgloss.AdaptiveColor{Light: "#E2E4E8", Dark: "#262A31"} // hairlines, card borders
	surface = lipgloss.AdaptiveColor{Light: "#EEF0F3", Dark: "#171A20"} // keycaps, pills, input fields
	selBg   = lipgloss.AdaptiveColor{Light: "#E3EDFB", Dark: "#172436"} // selected row bar
	accent  = lipgloss.AdaptiveColor{Light: "#0A64D8", Dark: "#3291FF"} // focus, active text, spinner
	okColor = lipgloss.AdaptiveColor{Light: "#1A7F37", Dark: "#3FB950"} // running, success
	warnCol = lipgloss.AdaptiveColor{Light: "#9A6700", Dark: "#D29922"} // warnings
	badCol  = lipgloss.AdaptiveColor{Light: "#CF222E", Dark: "#F85149"} // errors, exited

	// canvas is the assumed terminal background. It is only used as the target
	// of fades (never painted).
	canvas = lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#0D1117"}

	dimColor  = muted
	badColor  = badCol
	warnColor = warnCol

	inkStyle    = lipgloss.NewStyle().Foreground(ink)
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(ink)
	dimStyle    = lipgloss.NewStyle().Foreground(muted)
	faintStyle  = lipgloss.NewStyle().Foreground(faint)
	headStyle   = faintStyle
	selStyle    = lipgloss.NewStyle().Foreground(accent).Bold(true)
	errStyle    = lipgloss.NewStyle().Foreground(badCol)
	okStyle     = lipgloss.NewStyle().Foreground(okColor)
	warnStyle   = lipgloss.NewStyle().Foreground(warnCol)
	keyStyle    = lipgloss.NewStyle().Foreground(accent)
	footerStyle = lipgloss.NewStyle().Foreground(muted)
	capStyle    = lipgloss.NewStyle().Foreground(ink).Background(surface).Padding(0, 1)
	pillStyle   = lipgloss.NewStyle().Foreground(ink).Background(surface).Bold(true).Padding(0, 1)
	barStyle    = lipgloss.NewStyle().Foreground(ink).Background(selBg)
	cardStyle   = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lineCol).Padding(0, 2)
	modalStyle  = cardStyle
)

// Status glyphs: a glyph and a word, never colour alone.
func statusGlyph(s string) string {
	switch s {
	case model.StatusRunning:
		return "●"
	case model.StatusExited, model.StatusUnknown:
		return "✕"
	case "starting":
		return "◐"
	default:
		return "○"
	}
}

func statusColor(s string) lipgloss.AdaptiveColor {
	switch s {
	case model.StatusRunning:
		return okColor
	case model.StatusExited, model.StatusUnknown:
		return badCol
	case "starting":
		return warnCol
	default:
		return faint
	}
}

func statusStyle(s string) lipgloss.Style { return lipgloss.NewStyle().Foreground(statusColor(s)) }

// statusText is "● running": the glyph and the word.
func statusText(s string) string { return statusGlyph(s) + " " + s }

func trunc(s string, w int) string {
	if w <= 0 {
		return ""
	}
	return ansi.Truncate(s, w, "…")
}

// pad pads plain text to w cells (truncating if longer).
func pad(s string, w int) string {
	s = trunc(s, w)
	if n := lipgloss.Width(s); n < w {
		s += strings.Repeat(" ", w-n)
	}
	return s
}

// colWidths sizes columns to their content, capped, fitting into total.
func colWidths(header []string, rows [][]string, max []int, total int) []int {
	w := make([]int, len(header))
	for i, h := range header {
		w[i] = len(h)
	}
	for _, r := range rows {
		for i, c := range r {
			if i < len(w) {
				if n := lipgloss.Width(c); n > w[i] {
					w[i] = n
				}
			}
		}
	}
	for i := range w {
		if i < len(max) && max[i] > 0 && w[i] > max[i] {
			w[i] = max[i]
		}
	}
	// Shrink from the rightmost column leftwards (down to 4 cells each), the
	// first column (the name) last, until the row fits (2-cell gaps + edge).
	sum := func() int {
		n := 2
		for _, x := range w {
			n += x + 2
		}
		return n
	}
	if total <= 0 {
		return w
	}
	for i := len(w) - 1; i >= 0 && sum() > total; i-- {
		min := 4
		if i == 0 {
			min = 8
		}
		for w[i] > min && sum() > total {
			w[i]--
		}
	}
	return w
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
