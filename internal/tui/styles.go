package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/Enforc3rr/agentctl/internal/model"
)

var (
	accent    = lipgloss.AdaptiveColor{Light: "#1F5FBF", Dark: "#6EA8FE"}
	dimColor  = lipgloss.AdaptiveColor{Light: "#6B7280", Dark: "#8B949E"}
	okColor   = lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#4ADE80"}
	badColor  = lipgloss.AdaptiveColor{Light: "#B91C1C", Dark: "#F87171"}
	warnColor = lipgloss.AdaptiveColor{Light: "#A16207", Dark: "#FACC15"}

	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(accent)
	dimStyle    = lipgloss.NewStyle().Foreground(dimColor)
	headStyle   = lipgloss.NewStyle().Foreground(dimColor).Bold(true)
	selStyle    = lipgloss.NewStyle().Foreground(accent).Bold(true)
	errStyle    = lipgloss.NewStyle().Foreground(badColor)
	okStyle     = lipgloss.NewStyle().Foreground(okColor)
	warnStyle   = lipgloss.NewStyle().Foreground(warnColor)
	tabStyle    = lipgloss.NewStyle().Padding(0, 1).Foreground(dimColor)
	tabActive   = lipgloss.NewStyle().Padding(0, 1).Foreground(accent).Bold(true).Underline(true)
	modalStyle  = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(accent).Padding(0, 1)
	keyStyle    = lipgloss.NewStyle().Foreground(accent)
	footerStyle = lipgloss.NewStyle().Foreground(dimColor)
)

func statusStyle(s string) lipgloss.Style {
	switch s {
	case model.StatusRunning:
		return okStyle
	case model.StatusExited, model.StatusUnknown:
		return errStyle
	default:
		return dimStyle
	}
}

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
			if n := lipgloss.Width(c); n > w[i] {
				w[i] = n
			}
		}
	}
	for i := range w {
		if i < len(max) && max[i] > 0 && w[i] > max[i] {
			w[i] = max[i]
		}
	}
	// Shrink from the rightmost column leftwards (down to 4 cells each), the
	// first column (the name) last, until the row fits (2-cell gaps + cursor).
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

// hints renders "key action" pairs for the footer.
func hints(pairs ...string) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, keyStyle.Render(pairs[i])+" "+footerStyle.Render(pairs[i+1]))
	}
	return strings.Join(parts, footerStyle.Render("  ·  "))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
