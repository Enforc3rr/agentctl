package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// Step 2 of the new-agent wizard: "Permissions for <name>". One section per
// module chosen in step 1; each lists the roles that exist for the module,
// the module's presets and "+ New role…", all as checkboxes. It is a form
// whose body (keys and drawing) is this permsStep, so busy state, errors, the
// key prompt and the launch progress work like they do for any form.

type permOpt struct {
	app.RoleOption
	picked bool
	in     textinput.Model // the preset's parameter (repositories, namespace)
}

type permSection struct {
	mod  app.ModuleChoice
	opts []*permOpt
}

// permRow is one cursor position: an option, the parameter input under a
// ticked preset, or the "+ New role…" line that ends a section.
type permRow struct {
	sec   *permSection
	opt   *permOpt // nil: "+ New role…"
	param bool
}

type permsStep struct {
	m    *Model
	f    *form // this step
	back *form // step 1, kept with its values
	base app.LaunchOpts
	secs []*permSection
	cur  int
}

// permsStep opens step 2 for the modules picked in step 1 (names).
func (m *Model) permsStep(back *form, base app.LaunchOpts, mods []string) {
	p := &permsStep{m: m, back: back, base: base}
	labels := map[string]app.ModuleChoice{}
	for _, mc := range m.app.LaunchModules() {
		labels[mc.Name] = mc
	}
	old, _ := back.stash.(*permsStep)
	for _, name := range mods {
		if old != nil { // back and forward again: keep ticks and typed parameters
			var keep *permSection
			for _, sec := range old.secs {
				if sec.mod.Name == name {
					keep = sec
				}
			}
			if keep != nil {
				p.secs = append(p.secs, keep)
				continue
			}
		}
		mc, ok := labels[name]
		if !ok {
			mc = app.ModuleChoice{Name: name, Label: app.ModuleLabel(name)}
		}
		sec := &permSection{mod: mc}
		for _, o := range app.RoleOptions(m.st, name) {
			sec.opts = append(sec.opts, newPermOpt(o))
		}
		p.secs = append(p.secs, sec)
	}
	f := newForm("Permissions for " + base.Name)
	f.ext, f.submit, p.f = p, p.submit, f
	back.stash = p
	m.form = f
	p.syncFocus()
}

func newPermOpt(o app.RoleOption) *permOpt {
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = o.ParamHint
	in.Cursor.SetMode(cursor.CursorStatic)
	on := lipgloss.NewStyle().Background(surface)
	in.TextStyle, in.PlaceholderStyle, in.PromptStyle = on.Foreground(ink), on.Foreground(faint), on.Foreground(accent)
	in.Cursor.TextStyle = on.Foreground(ink)
	in.SetValue(o.Default)
	return &permOpt{RoleOption: o, in: in}
}

func (p *permsStep) rows() []permRow {
	var out []permRow
	for _, sec := range p.secs {
		for _, o := range sec.opts {
			out = append(out, permRow{sec: sec, opt: o})
			if o.picked && o.Param != "" {
				out = append(out, permRow{sec: sec, opt: o, param: true})
			}
		}
		out = append(out, permRow{sec: sec})
	}
	return out
}

func (p *permsStep) clamp() []permRow {
	rows := p.rows()
	p.cur = max(0, min(p.cur, len(rows)-1))
	return rows
}

// syncFocus focuses the parameter input under the cursor and blurs the rest.
func (p *permsStep) syncFocus() tea.Cmd {
	rows := p.clamp()
	var cmd tea.Cmd
	for _, sec := range p.secs {
		for _, o := range sec.opts {
			o.in.Blur()
		}
	}
	if r := rows[p.cur]; r.param {
		cmd = r.opt.in.Focus()
	}
	return cmd
}

func (p *permsStep) move(d int) tea.Cmd {
	rows := p.rows()
	p.cur = max(0, min(p.cur+d, len(rows)-1))
	return p.syncFocus()
}

// jump moves to the first row of the next (or previous) section.
func (p *permsStep) jump(d int) tea.Cmd {
	rows := p.rows()
	cur := rows[p.clamp2(rows)].sec
	first := func(sec *permSection) int {
		for i, r := range rows {
			if r.sec == sec {
				return i
			}
		}
		return 0
	}
	si := 0
	for i, s := range p.secs {
		if s == cur {
			si = i
		}
	}
	switch {
	case d < 0 && p.cur > first(cur):
		p.cur = first(cur)
	default:
		p.cur = first(p.secs[(si+d+len(p.secs))%len(p.secs)])
	}
	return p.syncFocus()
}

func (p *permsStep) clamp2(rows []permRow) int {
	p.cur = max(0, min(p.cur, len(rows)-1))
	return p.cur
}

func (p *permsStep) update(k tea.KeyMsg) (bool, tea.Cmd) {
	s := k.String()
	if s == "esc" {
		if p.f.busy {
			return true, nil
		}
		p.m.form = p.back // step 1, values kept
		p.back.err = ""
		return false, nil
	}
	if p.f.busy {
		return false, nil
	}
	r := p.clamp()[p.cur]
	switch s {
	case "up":
		return false, p.move(-1)
	case "down":
		return false, p.move(1)
	case "tab":
		return false, p.jump(1)
	case "shift+tab":
		return false, p.jump(-1)
	case "ctrl+s":
		return false, p.f.trySubmit()
	case "enter":
		if r.param {
			return false, p.move(1)
		}
		return false, p.activate(r)
	case " ", "space":
		if !r.param {
			return false, p.activate(r)
		}
	}
	if r.param {
		var cmd tea.Cmd
		r.opt.in, cmd = r.opt.in.Update(k)
		return false, cmd
	}
	return false, nil
}

// activate toggles an option, or opens role creation on the "+ New role…" row.
func (p *permsStep) activate(r permRow) tea.Cmd {
	if r.opt == nil {
		return p.newRole(r.sec)
	}
	r.opt.picked = !r.opt.picked
	if r.opt.picked && r.opt.Param != "" { // ask for the parameter right away
		for i, x := range p.rows() {
			if x.opt == r.opt && x.param {
				p.cur = i
			}
		}
	}
	return p.syncFocus()
}

// newRole opens role creation for the section's module; when the role is
// created, step 2 comes back with it ticked. Cancelling comes back too.
func (p *permsStep) newRole(sec *permSection) tea.Cmd {
	f, m := p.f, p.m
	cmd := m.openNewRole(sec.mod.Name, func(role string) tea.Cmd {
		if st, err := m.app.Load(); err == nil {
			m.st = st
		}
		m.form = f
		p.addCreated(sec, role)
		return nil
	})
	if nf := m.form; nf != nil && nf != f {
		prev := nf.onClose
		nf.onClose = func() tea.Cmd {
			if prev != nil {
				prev()
			}
			if m.form == nil {
				m.form = f
			}
			return nil
		}
	}
	return cmd
}

// addCreated lists a role that was just created (ticked) at the top of its section.
func (p *permsStep) addCreated(sec *permSection, role string) {
	var o *permOpt
	for _, x := range sec.opts {
		if !x.Preset && x.ID == role {
			o = x
		}
	}
	if o == nil {
		ro := app.RoleOption{ID: role, Title: role}
		if p.m.st != nil {
			if r, err := p.m.st.Role(role); err == nil {
				ro.Detail = app.RoleSummary(r)
			}
		}
		o = newPermOpt(ro)
		sec.opts = append([]*permOpt{o}, sec.opts...)
	}
	o.picked = true
	for i, r := range p.rows() {
		if r.opt == o && !r.param {
			p.cur = i
		}
	}
	p.syncFocus()
}

// submit collects the ticked roles and presets and launches.
func (p *permsStep) submit() tea.Cmd {
	o := p.base
	o.PresetArgs = map[string]map[string]string{}
	for _, sec := range p.secs {
		for _, op := range sec.opts {
			if !op.picked {
				continue
			}
			if !op.Preset {
				o.Roles = append(o.Roles, op.ID)
				continue
			}
			o.Presets = append(o.Presets, op.ID)
			if op.Param == "" {
				continue
			}
			v := strings.TrimSpace(op.in.Value())
			pr, _ := app.PresetByID(op.ID)
			if _, err := pr.Resolve(v); err != nil {
				p.f.err = err.Error()
				for i, r := range p.rows() {
					if r.opt == op && r.param {
						p.cur = i
					}
				}
				return p.syncFocus()
			}
			o.PresetArgs[op.ID] = map[string]string{op.Param: v}
		}
	}
	return p.m.startLaunch(p.f, o)
}

// footer lists the least important key last: the footer drops from the end.
func (p *permsStep) footer() string {
	return hints("space", "toggle", "tab", "next module", "ctrl+s", "create agent", "esc", "back", "↑/↓", "move")
}

// summary is "NAME will get: a, b" over everything ticked, or "no cloud access".
func (p *permsStep) summary() string {
	var names []string
	for _, sec := range p.secs {
		for _, o := range sec.opts {
			if o.picked {
				names = append(names, o.ID)
			}
		}
	}
	got := "no cloud access"
	if len(names) > 0 {
		got = strings.Join(names, ", ")
	}
	return p.base.Name + " will get: " + got
}

func (o *permOpt) detail() string {
	if o.Preset {
		if o.Param != "" {
			return "preset: creates a role for the " + o.Param + " you enter"
		}
		return "preset: creates role " + o.ID
	}
	d := o.Detail
	if o.Agents > 0 {
		d += fmt.Sprintf("  (used by %s)", plural(o.Agents, "agent", "agents"))
	}
	return d
}

// layout is the widths of the name and kind columns.
func (p *permsStep) nameWidth() int {
	n := 8
	for _, sec := range p.secs {
		for _, o := range sec.opts {
			n = max(n, lipgloss.Width(o.ID))
		}
	}
	return min(n, 18)
}

func (p *permsStep) rowLine(r permRow, sel bool, w int) string {
	a := 0.0
	if sel {
		a = 1 // only the cursor row gets the selection bar
	}
	nw := p.nameWidth()
	return renderBar(w, sel, a, func(base lipgloss.Style) string {
		switch {
		case r.param:
			r.opt.in.Width = max(8, w-6-lipgloss.Width(r.opt.Param)-4)
			return base.Render("      "+r.opt.Param+": ") + r.opt.in.View()
		case r.opt == nil:
			return base.Foreground(accent).Render("+ New " + r.sec.mod.Label + " role…")
		}
		o := r.opt
		box := base.Foreground(faint).Render("[ ] ")
		id := pad(ansi.Truncate(o.ID, nw, "…"), nw)
		name := base.Render(id)
		if o.picked {
			box = base.Foreground(accent).Render("[x] ")
			name = base.Bold(true).Render(id)
		}
		kind := "role"
		desc := o.Detail
		if o.Preset {
			kind, desc = "preset", o.Title
		}
		used := ""
		if o.Agents > 0 {
			used = " · used by " + plural(o.Agents, "agent", "agents")
		}
		room := w - 2 - 4 - nw - 2 - 6 - 2 - lipgloss.Width(used)
		if lipgloss.Width(desc) > room {
			desc = ansi.Truncate(desc, max(0, room), "…")
		}
		gap := base.Render("  ")
		return box + name + gap + base.Foreground(faint).Render(pad(kind, 6)) + gap + base.Foreground(muted).Render(desc) + base.Foreground(faint).Render(used)
	})
}

func (p *permsStep) hint(r permRow) string {
	switch {
	case r.param:
		return r.opt.ParamHint
	case r.opt == nil:
		return "Create a new " + r.sec.mod.Label + " role now; it comes back here ticked."
	case r.opt.Preset:
		h := r.opt.Detail + ". Creates the role when the agent is created (or reuses an identical one)."
		if r.opt.Warning != "" {
			h += "\nWarning: " + r.opt.Warning
		}
		return h
	}
	return r.opt.Detail
}

func (p *permsStep) view(width, height int) string {
	w := max(26, min(cardMaxOuter, width-2)-6)
	rows := p.clamp()
	var lines []string
	curLine := 0
	var prev *permSection
	for i, r := range rows {
		if r.sec != prev {
			if prev != nil {
				lines = append(lines, "")
			}
			prev = r.sec
			n := 0
			for _, o := range r.sec.opts {
				if o.picked {
					n++
				}
			}
			head := titleStyle.Render(r.sec.mod.Label)
			if n > 0 {
				head += keyStyle.Render(fmt.Sprintf("   %d selected", n))
			}
			lines = append(lines, head)
		}
		if i == p.cur {
			curLine = len(lines)
		}
		lines = append(lines, p.rowLine(r, i == p.cur, w))
		if r.opt != nil && !r.param && r.opt.Preset && r.opt.Warning != "" {
			a := 0.0
			if i == p.cur {
				a = 1 // the warning belongs to the focused row: same bar
			}
			for _, l := range wrapHint("! "+r.opt.Warning, w-6, 1) {
				lines = append(lines, renderBar(w, false, a, func(base lipgloss.Style) string {
					return base.Render("      ") + base.Foreground(warnCol).Render(l)
				}))
			}
		}
	}

	var errLines []string
	if p.f.err != "" {
		errLines = append(errLines, errStyle.Render("✕ "+p.f.err), "")
	}
	hl := wrapHint(p.hint(rows[p.cur]), w, 2)
	sum := wrapHint(p.summary(), w, 2)
	fixed := 6 + len(errLines) + strings.Count(p.f.err, "\n") + 1 + len(sum)
	if len(hl) > 0 {
		fixed += 1 + len(hl)
	}
	if avail := max(4, height-fixed); len(lines) > avail {
		first := max(0, min(curLine-avail/2, len(lines)-avail))
		last := first + avail
		win := append([]string(nil), lines[first:last]...)
		if first > 0 {
			win[0] = dimStyle.Render("  ↑ more")
		}
		if last < len(lines) {
			win[len(win)-1] = dimStyle.Render("  ↓ more")
		}
		lines = win
	}
	var b strings.Builder
	for _, l := range errLines {
		b.WriteString(l + "\n")
	}
	b.WriteString(strings.Join(lines, "\n"))
	b.WriteString("\n\n")
	for i, l := range sum {
		if i > 0 {
			b.WriteString("\n")
		}
		if i == 0 {
			head := p.base.Name + " will get: "
			b.WriteString(dimStyle.Render(head) + inkStyle.Render(strings.TrimPrefix(l, head)))
		} else {
			b.WriteString(inkStyle.Render(l))
		}
	}
	if len(hl) > 0 {
		b.WriteString("\n\n")
		for i, l := range hl {
			if i > 0 {
				b.WriteString("\n")
			}
			b.WriteString(faintStyle.Render(l))
		}
	}
	sub := keyStyle.Render("Step 2 of 2  ● ●") + "   " + dimStyle.Render("Pick roles. An agent can have several.")
	return renderCard(width, p.f.title, false, []string{sub}, b.String())
}
