package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// helpCard is the `?` view: two columns of keycap and description, grouped
// under faint labels.
func (m *Model) helpCard() string {
	type group struct {
		name string
		rows [][2]string
	}
	var groups []*group
	var cur *group
	rows := helpRows()
	rows = append(rows, [][2]string{
		{"Everywhere", ""},
		{"?", "this help"}, {"q", "back / quit"}, {"ctrl+c", "quit"},
	}...)
	for _, r := range rows {
		if r[1] == "" {
			cur = &group{name: r[0]}
			groups = append(groups, cur)
			continue
		}
		cur.rows = append(cur.rows, r)
	}
	// The group of the screen you are on comes first.
	title := strings.ToLower(m.cur().Title(m))
	if c, ok := m.cur().(Carded); ok {
		title = strings.ToLower(c.Under(m).Title(m))
	}
	for i, g := range groups {
		if i > 0 && strings.EqualFold(g.name, strings.Fields(title + " ")[0]) {
			groups = append([]*group{g}, append(groups[:i:i], groups[i+1:]...)...)
			break
		}
	}
	total := 0
	for _, g := range groups {
		total += len(g.rows) + 2
	}
	inner := max(40, m.width-4-6)
	colW := (inner - 3) / 2
	cols := [2][]string{}
	n, c := 0, 0
	for _, g := range groups {
		if c == 0 && n > 0 && n+len(g.rows)/2 > total/2 {
			c = 1
		}
		kw := 1
		for _, r := range g.rows {
			kw = max(kw, min(10, lipgloss.Width(r[0])))
		}
		cols[c] = append(cols[c], faintStyle.Render(g.name))
		n += len(g.rows) + 2
		room := max(10, colW-kw-3)
		for _, r := range g.rows {
			key := pad(r[0], kw)
			cap := keycap(strings.TrimRight(key, " ")) + strings.Repeat(" ", kw-lipgloss.Width(strings.TrimRight(key, " ")))
			for i, l := range wrapHint(r[1], room, 3) {
				if i == 0 {
					cols[c] = append(cols[c], cap+" "+dimStyle.Render(l))
				} else {
					cols[c] = append(cols[c], strings.Repeat(" ", kw+3)+dimStyle.Render(l))
				}
			}
		}
		cols[c] = append(cols[c], "")
	}
	height := max(len(cols[0]), len(cols[1]))
	height = min(height, max(4, m.bodyTotal()-4))
	var out []string
	for i := 0; i < height; i++ {
		l, r := "", ""
		if i < len(cols[0]) {
			l = cols[0][i]
		}
		if i < len(cols[1]) {
			r = cols[1][i]
		}
		out = append(out, pad(l, colW)+"   "+r)
	}
	return renderCardMax(m.width, m.width-4, "All keys", false, nil, strings.Join(out, "\n"))
}

// firstClause keeps the part of a help text before a colon or a bracket, so
// long descriptions fit a column.
func firstClause(s string) string {
	if i := strings.IndexAny(s, ":("); i > 8 {
		return strings.TrimSpace(s[:i])
	}
	return s
}
