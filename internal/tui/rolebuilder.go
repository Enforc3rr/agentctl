package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// The guided "New <module> role" form (create.go opens it with openNewRole).
// It is a normal form (form.go) plus a roleBuilder extension that adds:
//   - human labels, hints and examples instead of raw spec keys, with the
//     advanced fields folded under "Advanced ▸";
//   - pickers fed by the cloud (app.FieldOptions), e.g. the AWS accounts;
//   - an AI chat that fills the fields through the role designer (app.Design),
//     or an offer to set an AI up when none is configured.
// All logic that is not drawing or key handling lives in internal/app.

type rbKind int

const (
	kindText rbKind = iota
	kindList        // comma separated or one per line, stored as a list
	kindInt
	kindYAML // maps and lists of maps: YAML or JSON, parsed behind the scenes
)

func kindOf(typ string) rbKind {
	switch typ {
	case "string":
		return kindText
	case "[]string":
		return kindList
	case "int":
		return kindInt
	}
	return kindYAML
}

// advancedFields are folded under "Advanced ▸" (besides optional numbers).
var advancedFields = map[string]bool{
	"statements": true, "rules": true, "session_seconds": true, "token_lifetime_seconds": true,
	"token_seconds": true, "installation_id": true,
}

var fieldLabels = map[string]string{
	"session_seconds": "Session length", "token_lifetime_seconds": "Token lifetime", "token_seconds": "Token lifetime",
	"managed_policies": "Managed policies", "cluster_role": "Cluster role", "installation_id": "Installation ID",
	"pat_secret": "PAT secret name", "repositories": "Repositories", "statements": "Raw statements",
}

func humanLabel(name string) string {
	if l, ok := fieldLabels[name]; ok {
		return l
	}
	w := strings.ReplaceAll(name, "_", " ")
	if w == "" {
		return name
	}
	return strings.ToUpper(w[:1]) + w[1:]
}

var moduleTitles = map[string]string{"aws": "AWS", "gcp": "GCP", "github": "GitHub", "kubernetes": "Kubernetes"}

func moduleTitle(name string) string {
	if t, ok := moduleTitles[name]; ok {
		return t
	}
	return name
}

func capFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// splitItems turns "a, b" or one item per line (a paste) into a list.
func splitItems(s string) []string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	}
	var out []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' || r == '\t' || r == ' ' }) {
		if p = strings.Trim(p, `"'`); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// specText is how a spec value is shown in a field: lists as "a, b",
// structures as one-line JSON (which is YAML too).
func specText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []string:
		return strings.Join(x, ", ")
	case []any:
		simple := true
		var parts []string
		for _, e := range x {
			if s, ok := e.(string); ok && !strings.ContainsAny(s, ", \n") {
				parts = append(parts, s)
			} else {
				simple = false
			}
		}
		if simple {
			return strings.Join(parts, ", ")
		}
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
	}
	if b, err := json.Marshal(v); err == nil {
		return string(b)
	}
	return fmt.Sprint(v)
}

// rbField ties a form row to a role spec key.
type rbField struct {
	key      string // "name", "description" or the spec key
	idx      int    // row in the form
	spec     module.Field
	kind     rbKind
	advanced bool
	options  bool // the module has suggestions for it
	label    string
}

type chatLine struct{ who, text string } // who: you, ai, note, err

type rbPicker struct {
	field   int // rb.fields index
	opts    []app.FieldOption
	loading bool
	filter  textinput.Model
	cur     int
}

type roleBuilder struct {
	m         *Model
	f         *form
	in        module.Info
	fields    []*rbField
	byKey     map[string]*rbField
	adv       bool
	hasAdv    bool
	onCreated func(role string) tea.Cmd

	hintErr map[string]string // per field: why the picker has nothing
	pick    *rbPicker
	pickSeq int

	// AI
	ai        bool
	chatFocus bool
	chatIn    textinput.Model
	hist      []chatLine
	histOff   int
	thinking  bool
	seq       int
	cancel    context.CancelFunc
	approved  bool        // the user already saw what a request sends this session
	ready     *app.Design // prepared and waiting for enter
	showedMsg bool
	design    *app.Design // the last answer: its checks apply when saving
	designIdx int
	flashAt   map[string]time.Duration
	aiVal     map[string]string // what the AI put in a field: "✓ AI" shows while it is unchanged
	rev       *rbReview
}

// rbReview is the designer's verdict on the form as the AI left it.
type rbReview struct {
	sig         string
	ok          string
	warns, errs []string
}

const flashDur = 1100 * time.Millisecond

type (
	rbOptionsMsg struct {
		rb    *roleBuilder
		seq   int
		field string
		opts  []app.FieldOption
		err   error
	}
	rbPreparedMsg struct {
		rb  *roleBuilder
		seq int
		d   *app.Design
		err error
	}
	rbAnswerMsg struct {
		rb  *roleBuilder
		seq int
		d   *app.Design
		err error
	}
	rbResolvedMsg struct {
		rb  *roleBuilder
		key string
		opt app.FieldOption
		res app.FieldOption
		err error
	}
	rbAddedMsg struct {
		rb  *roleBuilder
		key string
		opt app.FieldOption
		err error
	}
	rbReviewMsg struct {
		rb     *roleBuilder
		f      *form
		sig    string
		errs   []string
		warns  []string
		accept bool
	}
)

// openNewRole opens the guided form to create a role of the given module.
// onCreated, if not nil, runs with the new role's name once it is saved (its
// command is returned to the program); it never runs when the form is cancelled.
// The roles screen's "new role" key and the new-agent flow both use it.
func (m *Model) openNewRole(moduleName string, onCreated func(role string) tea.Cmd) tea.Cmd {
	mod, err := m.app.Module(moduleName)
	if err != nil {
		m.setFlash(false, "%v", err)
		return nil
	}
	m.form = m.newRoleBuilder(mod.Info(), onCreated).f
	return nil
}

func (m *Model) newRoleBuilder(in module.Info, onCreated func(string) tea.Cmd) *roleBuilder {
	rb := &roleBuilder{m: m, in: in, onCreated: onCreated, byKey: map[string]*rbField{}, hintErr: map[string]string{}, flashAt: map[string]time.Duration{}, aiVal: map[string]string{}}
	f := newForm("New " + moduleTitle(in.Name) + " role")
	rb.f = f
	opt := map[string]bool{}
	for _, n := range m.app.FieldOptionFields(in.Name) {
		opt[n] = true
	}
	add := func(rf *rbField, fl *field) {
		rf.idx = len(f.fields) - 1
		rf.label = fl.label
		rb.fields = append(rb.fields, rf)
		rb.byKey[rf.key] = rf
		key := rf.key
		fl.tint = func() (lipgloss.Color, bool) { return rb.tint(key) }
		fl.after = func() string { return rb.aiMark(key) }
		if rf.options {
			fl.marker = "▾"
			base := fl.hint
			fl.hintFn = func(*field) string {
				if e := rb.hintErr[key]; e != "" {
					return base + "\n" + e
				}
				return base
			}
		}
	}
	nm := f.add("Name", "e.g. "+in.Name+"-reader", "Letters, digits, - and _. You give the role to agents by this name.", true)
	add(&rbField{key: "name", kind: kindText}, nm)
	ds := f.add("Description", "", "What the role is for (optional).", false)
	add(&rbField{key: "description", kind: kindText}, ds)

	var normal, advanced []module.Field
	for _, sf := range in.RoleSpec {
		if !sf.Required && (advancedFields[sf.Name] || kindOf(sf.Type) == kindInt) {
			advanced = append(advanced, sf)
		} else {
			normal = append(normal, sf)
		}
	}
	sort.SliceStable(normal, func(i, j int) bool { return normal[i].Required && !normal[j].Required })
	addSpec := func(sf module.Field, isAdv bool) {
		k := kindOf(sf.Type)
		rf := &rbField{key: sf.Name, spec: sf, kind: k, advanced: isAdv, options: opt[sf.Name]}
		ex := sf.Example
		if k == kindList {
			ex = strings.TrimSuffix(strings.TrimPrefix(ex, "["), "]")
		}
		if ex != "" {
			ex = "e.g. " + ex // a placeholder must not read like a value
		}
		fl := f.add(humanLabel(sf.Name), ex, specHint(sf, rf.options), sf.Required)
		if isAdv {
			fl.hidden = func() bool { return !rb.adv }
		}
		add(rf, fl)
	}
	for _, sf := range normal {
		addSpec(sf, false)
	}
	if len(advanced) > 0 {
		rb.hasAdv = true
		btn := f.add("", "", "", false)
		btn.button = true
		btn.text = func() string {
			if rb.adv {
				return "Advanced ▾  (enter to fold)"
			}
			var names []string
			for _, sf := range advanced {
				n := strings.ToLower(humanLabel(sf.Name))
				if sf.Name == "statements" {
					n = "statements"
				}
				names = append(names, n)
			}
			return "Advanced ▸  " + trunc(strings.Join(names, ", "), 36)
		}
		btn.press = func() tea.Cmd { rb.adv = !rb.adv; return nil }
	}
	for _, sf := range advanced {
		addSpec(sf, true)
	}

	rb.chatIn = textinput.New()
	rb.chatIn.Prompt = ""
	rb.chatIn.Placeholder = "what do you need? e.g. read-only to bucket logs-prod"
	rb.chatIn.CharLimit = 1000
	rb.chatIn.Cursor.SetMode(cursor.CursorStatic)
	on := lipgloss.NewStyle().Background(surface)
	rb.chatIn.TextStyle, rb.chatIn.PlaceholderStyle = on.Foreground(ink), on.Foreground(faint)
	rb.chatIn.Cursor.TextStyle = on.Foreground(ink)
	rb.ai = m.aiConfigured()
	rb.syncAI()

	f.hook = rb
	f.submit = rb.submit
	f.below = rb.dropdown
	return rb
}

func specHint(sf module.Field, options bool) string {
	h := capFirst(sf.Description)
	if h != "" && !strings.HasSuffix(h, ".") && !strings.HasSuffix(h, ")") {
		h += "."
	}
	switch kindOf(sf.Type) {
	case kindList:
		h += " Separate items with commas, or paste one per line."
	case kindInt:
		h += " A whole number."
	case kindYAML:
		h += " YAML or JSON."
	}
	if options {
		h += " Press space to choose from a list."
	}
	return strings.TrimSpace(h)
}

// syncAI keeps room for the "✓ AI" column only while an AI is configured.
func (rb *roleBuilder) syncAI() {
	rb.f.afterW = 0
	if rb.ai {
		rb.f.afterW = 5
	}
}

func (rb *roleBuilder) aiMark(key string) string {
	if v, ok := rb.aiVal[key]; ok && rb.f.value(rb.byKey[key].idx) == v {
		return "✓ AI"
	}
	return ""
}

// aiConfigured says whether the role designer has a backend to talk to.
func (m *Model) aiConfigured() bool {
	st := m.st
	if st == nil {
		var err error
		if st, err = m.app.Load(); err != nil {
			return false
		}
	}
	_, err := designBackendFn(st)
	return err == nil
}

// ---- values ----

func (rb *roleBuilder) value(key string) string { return rb.f.value(rb.byKey[key].idx) }

func (rb *roleBuilder) setValue(key, v string) {
	in := &rb.f.fields[rb.byKey[key].idx].in
	in.SetValue(v)
	in.CursorStart() // show the start of a long value, not past the box
}

// spec reads the form into a role spec. Lists and numbers are parsed by the
// type of the field; maps and lists of maps are YAML, like `--set`.
func (rb *roleBuilder) spec() (map[string]any, error) {
	spec := map[string]any{}
	for _, rf := range rb.fields[2:] {
		v := rb.f.value(rf.idx)
		if v == "" {
			continue
		}
		switch rf.kind {
		case kindText:
			spec[rf.key] = v
		case kindList:
			if items := splitItems(v); len(items) > 0 {
				l := make([]any, len(items))
				for i, s := range items {
					l[i] = s
				}
				spec[rf.key] = l
			}
		case kindInt:
			n, err := strconv.Atoi(v)
			if err != nil {
				return nil, fieldErr{rf, rf.label + " must be a whole number"}
			}
			spec[rf.key] = n
		default:
			spec[rf.key] = app.ParseSpecValue(v)
		}
	}
	return app.NormalizeSpec(spec).(map[string]any), nil
}

type fieldErr struct {
	rf  *rbField
	msg string
}

func (e fieldErr) Error() string { return e.msg }

// submit is the form's save: the designer's checks when the AI proposed the
// role, the catalogue check otherwise.
func (rb *roleBuilder) submit() tea.Cmd {
	m, f := rb.m, rb.f
	spec, err := rb.spec()
	if err != nil {
		f.err = err.Error()
		if fe, ok := err.(fieldErr); ok {
			if fe.rf.advanced {
				rb.adv = true
			}
			return f.setFocus(fe.rf.idx)
		}
		return nil
	}
	if rb.design == nil {
		return m.submitRole(f, rb.in, spec)
	}
	// The AI proposed this role: its safety review runs on what is in the form
	// now. Errors block saving; warnings need a second ctrl+s.
	sig := f.signature()
	accept := f.confirmed == sig
	d, i, name, desc, mod := rb.design, rb.designIdx, f.value(0), f.value(1), rb.in.Name
	f.busy = true
	return m.startBusy("checking "+name+"…", func() tea.Msg {
		if err := d.SetSpec(i, name, desc, spec); err != nil {
			return roleCreatedMsg{f: f, name: name, module: mod, err: err}
		}
		var errs, warns []string
		d.With(func(rs []*app.DesignRole) { errs, warns = rs[i].Errors, rs[i].Warnings })
		if len(errs) > 0 || (len(warns) > 0 && !accept) {
			return rbReviewMsg{rb: rb, f: f, sig: sig, errs: errs, warns: warns}
		}
		return roleCreatedMsg{f: f, name: name, module: mod, err: d.Create(i, true)}
	})
}

func (m *Model) onRoleReview(msg rbReviewMsg) tea.Cmd {
	m.clearBusy("checking " + msg.f.value(0) + "…")
	m.busy = ""
	f := msg.f
	f.busy = false
	if m.form != f {
		return nil
	}
	var lines []string
	for _, e := range msg.errs {
		lines = append(lines, e)
	}
	if len(msg.errs) == 0 {
		for _, w := range msg.warns {
			lines = append(lines, "warning: "+w)
		}
		lines = append(lines, "Fix them, or press ctrl+s again to save anyway.")
		f.confirmed = msg.sig
	} else {
		lines = append(lines, "This role cannot be saved until these are fixed.")
	}
	f.err = strings.Join(lines, "\n")
	return nil
}

// ---- flash ----

func (rb *roleBuilder) tint(key string) (lipgloss.Color, bool) {
	at, ok := rb.flashAt[key]
	if !ok || !rb.m.fx() {
		return "", false
	}
	d := rb.m.anim.clock - at
	if d < 0 || d >= flashDur {
		return "", false
	}
	t := ease(float64(d) / float64(flashDur))
	return lipgloss.Color(mixHex(resolve(okColor), resolve(ink), t)), true
}

// rbFlashing reports whether a field the AI filled is still lit (the clock
// keeps ticking for it).
func (m *Model) rbFlashing() bool {
	if m.form == nil {
		return false
	}
	rb, ok := m.form.hook.(*roleBuilder)
	if !ok {
		return false
	}
	for _, at := range rb.flashAt {
		if d := m.anim.clock - at; d >= 0 && d < flashDur {
			return true
		}
	}
	return false
}

// ---- keys ----

func (rb *roleBuilder) footer(f *form) string {
	switch {
	case rb.pick != nil:
		return hints("↑/↓", "choose", "enter", "pick", "esc", "close", "type", "filter")
	case rb.ready != nil:
		return hints("enter", "send", "tab", "show message", "esc", "cancel")
	case rb.thinking:
		return hints("esc", "stop")
	case rb.chatFocus:
		return hints("enter", "send", "↑/↓", "scroll", "tab", "fields", "ctrl+s", "save", "esc", "back to fields")
	}
	ai := "set up AI"
	if rb.ai {
		ai = "AI chat"
	}
	if fl := f.fields[f.focus]; fl.button {
		return hints("enter", "show/hide", "tab", "next", "ctrl+a", ai, "ctrl+s", "save", "esc", "cancel")
	}
	if rb.focusedHasOptions() {
		return hints("space", "choose", "tab", "next", "ctrl+a", ai, "ctrl+s", "save", "esc", "cancel")
	}
	return hints("tab", "next", "enter", "next / save", "ctrl+a", ai, "ctrl+s", "save", "esc", "cancel")
}

func (rb *roleBuilder) focusedHasOptions() bool {
	for _, rf := range rb.fields {
		if rf.idx == rb.f.focus {
			return rf.options
		}
	}
	return false
}

func (rb *roleBuilder) key(f *form, k tea.KeyMsg) (bool, tea.Cmd) {
	s := k.String()
	if f.busy {
		return false, nil
	}
	if rb.pick != nil {
		return true, rb.pickKey(k)
	}
	if rb.ready != nil {
		switch s {
		case "enter":
			d := rb.ready
			rb.ready, rb.approved = nil, true
			return true, rb.ask(d)
		case "tab":
			if !rb.showedMsg {
				_, user := rb.ready.Preview()
				rb.note("note", "Exactly what is sent:\n"+user)
				rb.showedMsg = true
			}
			return true, nil
		case "esc":
			rb.abort("Cancelled: nothing was sent.")
			return true, nil
		}
		return true, nil
	}
	if rb.thinking {
		if s == "esc" {
			rb.abort("Cancelled.")
			return true, nil
		}
		if rb.chatFocus && s != "ctrl+s" && s != "ctrl+a" {
			return true, nil
		}
	}
	if s == "esc" && !rb.chatFocus {
		rb.cancelReq() // closing the form: stop a request still running
		return false, nil
	}
	if s == "ctrl+a" {
		if !rb.ai {
			return true, rb.setupAI()
		}
		return true, rb.focusChat(!rb.chatFocus)
	}
	if rb.chatFocus {
		return true, rb.chatKey(k)
	}
	fl := f.fields[f.focus]
	if rb.ai && (s == "tab" || s == "down") && f.focus == lastShown(f) && !fl.button {
		return true, rb.focusChat(true)
	}
	if rb.ai && (s == "shift+tab" || s == "up") && f.focus == firstShown(f) {
		return true, rb.focusChat(true)
	}
	if rb.focusedHasOptions() && (s == " " || s == "space" || (s == "enter" && strings.TrimSpace(fl.in.Value()) == "")) {
		return true, rb.openPicker()
	}
	return false, nil
}

func lastShown(f *form) int {
	v := f.shown()
	if len(v) == 0 {
		return 0
	}
	return v[len(v)-1]
}

func firstShown(f *form) int {
	v := f.shown()
	if len(v) == 0 {
		return 0
	}
	return v[0]
}

// focusChat moves the focus into the chat input (on) or back to the fields.
func (rb *roleBuilder) focusChat(on bool) tea.Cmd {
	rb.chatFocus = on
	rb.f.fields[rb.f.focus].in.Blur()
	if on {
		return rb.chatIn.Focus()
	}
	rb.chatIn.Blur()
	return rb.f.fields[rb.f.focus].in.Focus()
}

func (rb *roleBuilder) chatKey(k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "esc", "tab", "shift+tab":
		return rb.focusChat(false)
	case "ctrl+s":
		return rb.f.trySubmit()
	case "up":
		rb.histOff++
		return nil
	case "down":
		rb.histOff = max(0, rb.histOff-1)
		return nil
	case "pgup":
		rb.histOff += 5
		return nil
	case "pgdown":
		rb.histOff = max(0, rb.histOff-5)
		return nil
	case "enter":
		text := strings.TrimSpace(rb.chatIn.Value())
		if text == "" {
			return nil
		}
		return rb.startChat(text)
	}
	var cmd tea.Cmd
	rb.chatIn, cmd = rb.chatIn.Update(k)
	return cmd
}

// ---- AI setup ----

// setupAI opens the API key form for the AI the designer can use without
// extra flags; the role form comes back with its values kept, on save and on esc.
func (rb *roleBuilder) setupAI() tea.Cmd {
	m, saved := rb.m, rb.f
	m.setKeyForm(model.ProviderAnthropic, func(m *Model) tea.Cmd {
		m.form = saved
		rb.ai = m.aiConfigured()
		rb.syncAI()
		if rb.ai {
			rb.note("note", "AI is ready. Describe the access you need and I will fill in the form.")
			return rb.focusChat(true)
		}
		return nil
	})
	if k := m.form; k != nil {
		k.back = saved
		k.intro = append([]string{"Used by the AI help in the role form (the claude CLI works too, without a key)."}, k.intro...)
	}
	return nil
}

// ---- picker ----

func (rb *roleBuilder) openPicker() tea.Cmd {
	m := rb.m
	var rf *rbField
	for _, x := range rb.fields {
		if x.idx == rb.f.focus {
			rf = x
		}
	}
	if rf == nil || !rf.options {
		return nil
	}
	in := textinput.New()
	in.Prompt = "> "
	in.Placeholder = "type to filter"
	in.Cursor.SetMode(cursor.CursorStatic)
	rb.pick = &rbPicker{field: indexOf(rb.fields, rf), loading: true, filter: in}
	rb.hintErr[rf.key] = ""
	rb.f.fields[rf.idx].in.Blur()
	rb.pickSeq++
	seq, a, mod, key := rb.pickSeq, m.app, rb.in.Name, rf.key
	return tea.Batch(rb.pick.filter.Focus(), m.startBusy("loading "+strings.ToLower(rf.label)+" choices…", func() tea.Msg {
		o, err := a.FieldOptions(context.Background(), mod, key)
		return rbOptionsMsg{rb, seq, key, o, err}
	}))
}

func indexOf(fs []*rbField, rf *rbField) int {
	for i, x := range fs {
		if x == rf {
			return i
		}
	}
	return 0
}

func (m *Model) onRBOptions(msg rbOptionsMsg) tea.Cmd {
	rb := msg.rb
	m.clearBusy("loading " + strings.ToLower(rb.byKey[msg.field].label) + " choices…")
	if rb.pick == nil || msg.seq != rb.pickSeq {
		return nil
	}
	rb.pick.loading = false
	switch {
	case msg.err != nil:
		rb.hintErr[msg.field] = "Could not list the choices (" + shortErr(msg.err) + "): type the value instead."
		rb.closePicker()
	case len(msg.opts) == 0:
		rb.hintErr[msg.field] = "Nothing to choose from here: type the value."
		rb.closePicker()
	default:
		rb.pick.opts = msg.opts
	}
	return nil
}

func shortErr(err error) string {
	s := strings.Join(strings.Fields(err.Error()), " ")
	return trunc(s, 110)
}

func (rb *roleBuilder) closePicker() tea.Cmd {
	rb.pick = nil
	return rb.f.fields[rb.f.focus].in.Focus()
}

// visible are the options matching the filter, then the "Other…" row (index
// len(visible)).
func (p *rbPicker) visible() []app.FieldOption {
	q := strings.ToLower(strings.TrimSpace(p.filter.Value()))
	var out []app.FieldOption
	for _, o := range p.opts {
		if q == "" || strings.Contains(strings.ToLower(o.Value+" "+o.Label+" "+o.Hint), q) {
			out = append(out, o)
		}
	}
	return out
}

func (rb *roleBuilder) pickKey(k tea.KeyMsg) tea.Cmd {
	p := rb.pick
	if p.loading {
		if k.String() == "esc" {
			rb.pickSeq++
			rb.m.clearBusy("loading " + strings.ToLower(rb.fields[p.field].label) + " choices…")
			return rb.closePicker()
		}
		return nil
	}
	vis := p.visible()
	switch k.String() {
	case "esc":
		return rb.closePicker()
	case "up":
		p.cur = max(0, p.cur-1)
	case "down":
		p.cur = min(len(vis), p.cur+1)
	case "enter":
		rf := rb.fields[p.field]
		fl := rb.f.fields[rf.idx]
		switch {
		case p.cur < len(vis):
			return rb.choose(rf, vis[p.cur])
		case strings.TrimSpace(p.filter.Value()) != "":
			fl.in.SetValue(strings.TrimSpace(p.filter.Value()))
		}
		rb.pick = nil
		if p.cur >= len(vis) && strings.TrimSpace(p.filter.Value()) == "" {
			return fl.in.Focus() // "Other…": back to the text field to type it
		}
		return rb.f.step(1)
	default:
		var cmd tea.Cmd
		p.filter, cmd = p.filter.Update(k)
		p.cur = 0
		return cmd
	}
	return nil
}

// ---- chat ----

func (rb *roleBuilder) note(who, text string) {
	rb.hist = append(rb.hist, chatLine{who, text})
	rb.histOff = 0
}

func (rb *roleBuilder) cancelReq() {
	rb.seq++
	if rb.cancel != nil {
		rb.cancel()
		rb.cancel = nil
	}
	rb.m.clearBusy("preparing the request…")
	rb.m.clearBusy("waiting for the assistant…")
	rb.thinking, rb.ready = false, nil
}

func (rb *roleBuilder) abort(text string) {
	rb.cancelReq()
	rb.note("note", text)
}

// prompt is the user's words plus the form as it is now, so a follow-up
// refines what is there. Secrets never get here (the forms have no secret
// fields) and PrepareDesign redacts known secret values again.
func (rb *roleBuilder) prompt(text string) string {
	var b strings.Builder
	b.WriteString(text)
	fmt.Fprintf(&b, "\n\nThe user is filling in a %s role form. Return ONE complete %s role (module %q). Current form values (keep them unless the request changes them):\n", rb.in.Name, rb.in.Name, rb.in.Name)
	for _, rf := range rb.fields {
		if v := rb.f.value(rf.idx); v != "" {
			fmt.Fprintf(&b, "- %s: %s\n", rf.key, trunc(v, 400))
		}
	}
	var earlier []string
	for _, h := range rb.hist {
		if h.who == "you" {
			earlier = append(earlier, h.text)
		}
	}
	if n := len(earlier); n > 1 {
		b.WriteString("Earlier requests in this chat (oldest first):\n")
		for _, e := range earlier[max(0, n-6) : n-1] {
			fmt.Fprintf(&b, "- %s\n", trunc(e, 300))
		}
	}
	return b.String()
}

func (rb *roleBuilder) startChat(text string) tea.Cmd {
	m := rb.m
	if rb.thinking || m.busy != "" && rb.ready == nil && rb.pick != nil {
		return nil
	}
	prompt := rb.prompt(text)
	rb.note("you", text)
	rb.chatIn.SetValue("")
	rb.seq++
	seq := rb.seq
	ctx, cancel := context.WithCancel(context.Background())
	rb.cancel = cancel
	rb.thinking = true
	a, mod := m.app, rb.in.Name
	return m.startBusy("preparing the request…", func() tea.Msg {
		d, err := a.PrepareDesign(ctx, app.DesignRequest{Prompt: prompt, Modules: []string{mod}})
		return rbPreparedMsg{rb, seq, d, err}
	})
}

func (m *Model) onRBPrepared(msg rbPreparedMsg) tea.Cmd {
	rb := msg.rb
	if msg.seq != rb.seq {
		return nil // cancelled
	}
	m.clearBusy("preparing the request…")
	if msg.err != nil {
		rb.thinking = false
		rb.note("err", msg.err.Error())
		return nil
	}
	if rb.approved {
		return rb.ask(msg.d)
	}
	system, user := msg.d.Preview()
	rb.thinking, rb.ready, rb.showedMsg = false, msg.d, false
	rb.note("note", fmt.Sprintf("Ready to send %d bytes (no secrets). Enter sends, tab shows it, esc cancels.", len(system)+len(user)))
	return nil
}

func (rb *roleBuilder) ask(d *app.Design) tea.Cmd {
	m := rb.m
	seq, st := rb.seq, m.st
	ctx, cancel := context.WithCancel(context.Background())
	if rb.cancel != nil {
		rb.cancel()
	}
	rb.cancel, rb.thinking = cancel, true
	return m.startBusy("waiting for the assistant…", func() tea.Msg {
		if st == nil {
			return rbAnswerMsg{rb, seq, d, fmt.Errorf("state not loaded yet")}
		}
		be, err := designBackendFn(st)
		if err != nil {
			return rbAnswerMsg{rb, seq, d, err}
		}
		return rbAnswerMsg{rb, seq, d, d.Ask(ctx, be)}
	})
}

func (m *Model) onRBAnswer(msg rbAnswerMsg) tea.Cmd {
	rb := msg.rb
	if msg.seq != rb.seq {
		return nil
	}
	m.clearBusy("waiting for the assistant…")
	rb.thinking = false
	if msg.err != nil {
		rb.note("err", msg.err.Error())
		return nil
	}
	return rb.apply(msg.d)
}

// apply fills the form from the designer's role for this module and says what
// changed, with the designer's own warnings.
func (rb *roleBuilder) apply(d *app.Design) tea.Cmd {
	var r app.DesignRole
	idx := -1
	readOnly := false
	d.With(func(rs []*app.DesignRole) {
		readOnly = d.ReadOnly
		for i, x := range rs {
			if x.Module == rb.in.Name {
				r, idx = *x, i
				return
			}
		}
	})
	if idx < 0 {
		rb.note("ai", "I did not propose a "+moduleTitle(rb.in.Name)+" role for that. Try rephrasing what you need.")
		return nil
	}
	rb.design, rb.designIdx = d, idx
	var changed []string
	set := func(key, v string) {
		rf, ok := rb.byKey[key]
		if !ok || v == "" || rb.f.value(rf.idx) == v {
			return
		}
		rb.setValue(key, v)
		rb.aiVal[key] = v
		rb.flashAt[key] = rb.m.anim.clock
		if rf.advanced {
			rb.adv = true
		}
		changed = append(changed, strings.ToLower(rf.label))
	}
	set("name", r.Name)
	set("description", r.Description)
	for _, rf := range rb.fields[2:] {
		if v, ok := r.Spec[rf.key]; ok {
			set(rf.key, specText(v))
		}
	}
	rv := &rbReview{sig: rb.f.signature(), warns: r.Warnings, errs: r.Errors}
	mode := "can write"
	if readOnly {
		mode = "read-only"
	}
	rv.ok = "✓ Review: " + mode
	if n := len(r.Permissions); n > 0 {
		rv.ok += fmt.Sprintf(" · %d permissions", n)
	}
	rv.ok += " · no warnings"
	rb.rev = rv
	var out []string
	if d.Notes != "" {
		out = append(out, d.Notes)
	}
	if r.Notes != "" {
		out = append(out, r.Notes)
	}
	if len(changed) > 0 {
		out = append(out, "Filled in: "+strings.Join(changed, ", ")+". Edit anything, or ask for changes.")
	} else {
		out = append(out, "Nothing to change in the form. Ask for something different?")
	}
	for _, w := range r.Warnings {
		out = append(out, "! "+w)
	}
	for _, x := range r.Dropped {
		out = append(out, "dropped "+x.ID+": "+x.Reason)
	}
	for _, e := range r.Errors {
		out = append(out, "✕ "+e)
	}
	rb.note("ai", strings.Join(out, "\n"))
	return nil
}

// choose applies a picked choice. One whose account is not known yet is
// looked up again first; one that needs a settings entry (a local AWS
// profile) asks before adding it, so the role works when it is bound.
func (rb *roleBuilder) choose(rf *rbField, o app.FieldOption) tea.Cmd {
	m := rb.m
	fl := rb.f.fields[rf.idx]
	rb.pick = nil
	switch {
	case o.Unresolved:
		a, mod := m.app, rb.in.Name
		key := rf.key
		resolve := func(allow bool) tea.Cmd {
			return m.startBusy("looking up "+o.Value+"…", func() tea.Msg {
				res, err := a.ResolveFieldOption(context.Background(), mod, key, o, allow)
				return rbResolvedMsg{rb, key, o, res, err}
			})
		}
		if o.Confirm == "" {
			return resolve(false)
		}
		// resolving runs the profile's credentials command or login: ask first
		m.modal = &modal{
			title: "Look up the account?",
			body:  []string{o.Confirm},
			opts: []option{
				{"y", "look it up", func() tea.Cmd { return resolve(true) }},
				{"n", "cancel", func() tea.Cmd { return rb.f.fields[rf.idx].in.Focus() }},
			},
			cursor: 1,
		}
		return nil
	case o.Needs != nil:
		needs, a, mod, key := *o.Needs, m.app, rb.in.Name, rf.key
		m.modal = &modal{
			title: "Add to AWS settings?",
			body:  []string{needs.Question},
			opts: []option{
				{"y", "add and use it", func() tea.Cmd {
					return m.startBusy("saving…", func() tea.Msg {
						return rbAddedMsg{rb, key, o, a.AddConfigEntry(mod, needs)}
					})
				}},
				{"n", "cancel", func() tea.Cmd { return rb.f.fields[rf.idx].in.Focus() }},
			},
		}
		return nil
	}
	fl.in.SetValue(o.Value)
	fl.in.CursorStart()
	return rb.f.step(1)
}

func (m *Model) onRBResolved(msg rbResolvedMsg) tea.Cmd {
	rb := msg.rb
	m.clearBusy("looking up " + msg.opt.Value + "…")
	rf := rb.byKey[msg.key]
	if msg.err != nil {
		rb.hintErr[msg.key] = "Could not find the account of " + msg.opt.Value + " (" + shortErr(msg.err) + "): type the account id instead."
		return rb.f.setFocus(rf.idx)
	}
	if msg.res.Unresolved {
		return nil
	}
	return rb.choose(rf, msg.res)
}

func (m *Model) onRBAdded(msg rbAddedMsg) tea.Cmd {
	rb := msg.rb
	m.clearBusy("saving…")
	rf := rb.byKey[msg.key]
	if msg.err != nil {
		rb.hintErr[msg.key] = "Could not add it to the settings: " + shortErr(msg.err)
		m.setFlash(false, "%v", msg.err)
		return rb.f.setFocus(rf.idx)
	}
	fl := rb.f.fields[rf.idx]
	fl.in.SetValue(msg.opt.Value)
	fl.in.CursorStart()
	m.setFlash(true, "Added %s to the settings.", msg.opt.Value)
	return tea.Batch(loadCmd(m.app), rb.f.step(1))
}
