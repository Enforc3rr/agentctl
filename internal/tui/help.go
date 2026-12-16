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
		n += len(g.rows) + 2
		cols[c] = append(cols[c], g.name)
		for _, r := range g.rows {
			cols[c] = append(cols[c], r[0]+hintKV+r[1])
		}
		cols[c] = append(cols[c], "")
	}
	var rendered [2][]string
	for ci := range cols {
		kw := 1 // one key column per side: the widest key, at most 14
		for _, l := range cols[ci] {
			if k, _, ok := strings.Cut(l, hintKV); ok {
				kw = max(kw, min(14, lipgloss.Width(k)))
			}
		}
		room := max(10, colW-kw-3)
		for _, l := range cols[ci] {
			k, d, ok := strings.Cut(l, hintKV)
			if !ok {
				if l != "" {
					l = faintStyle.Render(l)
				}
				rendered[ci] = append(rendered[ci], l)
				continue
			}
			keys := wrapKey(k, kw)
			desc := wrapHint(d, room, 1000)
			for i := 0; i < max(len(keys), len(desc)); i++ {
				left := strings.Repeat(" ", kw+2)
				if i < len(keys) {
					left = keycap(keys[i]) + strings.Repeat(" ", kw-lipgloss.Width(keys[i]))
				}
				right := ""
				if i < len(desc) {
					right = dimStyle.Render(desc[i])
				}
				rendered[ci] = append(rendered[ci], left+" "+right)
			}
		}
	}
	height := max(len(rendered[0]), len(rendered[1]))
	view := max(4, m.bodyTotal()-4)
	var out []string
	for i := 0; i < height; i++ {
		l, r := "", ""
		if i < len(rendered[0]) {
			l = rendered[0][i]
		}
		if i < len(rendered[1]) {
			r = rendered[1][i]
		}
		out = append(out, pad(l, colW)+"   "+r)
	}
	if height > view {
		room := view - 2 // two lines for the markers
		m.helpMax = height - room
		m.helpOff = max(0, min(m.helpOff, m.helpMax))
		top := out[m.helpOff : m.helpOff+room]
		up, down := faintStyle.Render("↑ more"), faintStyle.Render("↓ more")
		if m.helpOff == 0 {
			up = ""
		}
		if m.helpOff == m.helpMax {
			down = ""
		}
		out = append(append([]string{up}, top...), down)
	} else {
		m.helpMax, m.helpOff = 0, 0
	}
	return renderCardMax(m.width, m.width-4, "All keys", false, nil, strings.Join(out, "\n"))
}

// wrapKey splits a key longer than w over lines (at spaces, else by width).
func wrapKey(k string, w int) []string {
	if lipgloss.Width(k) <= w {
		return []string{k}
	}
	var out []string
	cur := ""
	for _, word := range strings.Fields(k) {
		switch {
		case cur == "":
			cur = word
		case lipgloss.Width(cur)+1+lipgloss.Width(word) <= w:
			cur += " " + word
		default:
			out = append(out, cur)
			cur = word
		}
	}
	return append(out, cur)
}

// firstClause keeps the part of a help text before a colon or a bracket, so
// long descriptions fit a column.
func firstClause(s string) string {
	if i := strings.IndexAny(s, ":("); i > 8 {
		return strings.TrimSpace(s[:i])
	}
	return s
}
