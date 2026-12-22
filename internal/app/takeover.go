package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

// Take over from an old agent. The old agent may have been compromised or
// misled, so everything it wrote is hostile input for the new one:
//
//   - the handover note is built by code from bounded, redacted fields of the
//     run records, never by pasting a transcript;
//   - no credential, token, key file or host path of the old agent reaches the
//     new one (roles are bound again, so each login is the new agent's own);
//   - the new agent may read the old transcripts only through a grant
//     (readers.go), read-only, and is told they are data.

// TakeOverLabel marks an agent made by a take-over with the old agent's name,
// so a retry finds it and carries on.
const TakeOverLabel = "takeover-from"

// Bounds of the note.
const (
	NoteMax        = 4 << 10
	noteRuns       = 20
	noteField      = 200
	noteCommands   = 8
	noteCommandLen = 140
	// SummaryWait bounds the optional AI-written summary.
	SummaryWait = 30 * time.Second
	summaryMax  = 1 << 10
)

// TakeOverOpts are the choices of a take-over.
type TakeOverOpts struct {
	Name string // default OLD-2 (the next free number)
	Kind string // "" keeps the old agent's AI; claude-code or codex to change it
	// WithPredecessors also lets the new agent read the transcripts the old
	// agent could read (its own predecessors), when the owner agrees.
	WithPredecessors bool
	// Summarize, if set, may add a short summary on top of the plain note. It
	// is given the plain note and has SummaryWait to answer; its failure or
	// slowness changes nothing. Its answer is untrusted data like the rest.
	Summarize func(ctx context.Context, plain string) (string, error)
}

// ReviewLine is one row of the review.
type ReviewLine struct{ Label, Value string }

// TakeOverPlan is what the owner reviews.
type TakeOverPlan struct {
	Old, New         string
	OldKind, NewKind string
	Lines            []ReviewLine
	Steps            []string
	Warnings         []string
	Errors           []string // non-empty blocks TakeOverExecute
	Running          bool     // the old agent is running now
	Resume           bool     // the new agent exists from an earlier try
	Runs             int      // runs the note is written from
	Transcripts      int      // transcripts the new agent may read
	Note             string   // the plain note, as it will be written
	Predecessors     []string
	// What the generic review shows with its own rows and words (the same
	// data the planner fills in for a new agent).
	ScheduleWords, SessionText, AccessText string
	Commands                               []PlanCommandSet
	Alerts                                 *PlanAlerts
	opts                                   TakeOverOpts
	fp                                     string
	roles                                  []takeRole
}

// takeRole is one role to bind again, with the old binding's expiry.
type takeRole struct {
	Name    string     `json:"name"`
	Module  string     `json:"module"`
	Expires *time.Time `json:"expires,omitempty"`
}

// DefaultTakeOverName is OLD-2, or the next free number.
func DefaultTakeOverName(st *model.State, old string) string {
	base := strings.TrimRight(old, "-0123456789")
	if base == "" {
		base = old
	}
	if cut := strings.LastIndex(old, "-"); cut > 0 && regexp.MustCompile(`^\d+$`).MatchString(old[cut+1:]) {
		base = old[:cut]
	}
	for n := 2; ; n++ {
		name := fmt.Sprintf("%s-%d", base, n)
		if len(name) > 40 {
			name = fmt.Sprintf("take-over-%d", n)
		}
		if st == nil {
			return name
		}
		if _, err := st.Agent(name); err != nil {
			return name
		}
	}
}

func kindLabel(kind string) string {
	switch kind {
	case model.KindClaudeCode:
		return "Claude Code"
	case model.KindCodex:
		return "Codex"
	case model.KindBYOK:
		return "an API key agent"
	}
	return kind
}

// CanTakeOver says whether the agent is one to take over from: a managed local
// or docker agent that is not running, or is running but is down or failing.
// It does not decide for the caller; a running agent is stopped first.
func CanTakeOver(ag *model.Agent) bool {
	return ag != nil && ag.Managed != nil && (ag.Runtime.Type == "local" || ag.Runtime.Type == "docker")
}

// TakeOver builds the review for a new agent that takes over from old. It
// changes nothing.
func (a *App) TakeOver(ctx context.Context, oldRef string, o TakeOverOpts) (*TakeOverPlan, error) {
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	old, err := st.Agent(oldRef)
	if err != nil {
		return nil, err
	}
	if !CanTakeOver(old) {
		return nil, fmt.Errorf("%s is not a managed local or docker agent: there is nothing to take over", old.Name)
	}
	p := &TakeOverPlan{Old: old.Name, OldKind: old.Kind, opts: o}
	p.Running = a.agentRunning(old)
	p.NewKind = o.Kind
	if p.NewKind == "" {
		p.NewKind = old.Kind
	}
	fail := func(f string, args ...any) { p.Errors = append(p.Errors, fmt.Sprintf(f, args...)) }
	switch {
	case p.NewKind == old.Kind:
	case old.Kind == model.KindBYOK:
		fail("%s uses an API key directly: take over with the same kind, or create the new agent by hand", old.Name)
	case p.NewKind != model.KindClaudeCode && p.NewKind != model.KindCodex:
		fail("kind %q: use claude-code or codex", p.NewKind)
	}
	// name, and whether a retry finds its earlier work
	p.New = o.Name
	if p.New == "" {
		if rec := a.readTakeOver(old.ID); rec != nil {
			if _, e := st.Agent(rec.New); e == nil {
				p.New = rec.New // the first attempt's agent: a retry carries on with it
			}
		}
	}
	if p.New == "" {
		p.New = DefaultTakeOverName(st, old.Name)
		// an earlier try left an agent with our label: carry on with it
		for _, ag := range st.Agents {
			if ag.Labels[TakeOverLabel] == old.Name && ag.Managed != nil && ag.Kind == p.NewKind && !strings.HasPrefix(ag.Name, "x-") {
				if a.agentLooksUnfinished(st, ag) {
					p.New = ag.Name
					break
				}
			}
		}
	}
	if err := model.ValidName(p.New); err != nil {
		fail("%v", err)
	}
	if ex, err := st.Agent(p.New); err == nil {
		if ex.Labels[TakeOverLabel] == old.Name && ex.Kind == p.NewKind && ex.Managed != nil {
			p.Resume = true
		} else {
			fail("an agent called %s already exists: pick another name", p.New)
		}
	}
	if p.New == old.Name {
		fail("the new agent needs a name of its own")
	}
	spec := a.takeOverSpec(old, p.NewKind)
	// roles: on a retry the roles of the first attempt (the old agent may have
	// lost its bindings by now); otherwise the old agent's bindings
	var roleLines []string
	var roles []takeRole
	if rec := a.readTakeOver(old.ID); rec != nil && p.Resume && rec.New == p.New {
		// only what the first plan (kept in the state) recorded, never more,
		// and never an expiry later than the recorded one
		held := map[string]bool{}
		for _, b := range st.BindingsForAgent(old.ID) {
			if r := st.RoleByID(b.RoleID); r != nil {
				held[r.Name] = true
			}
		}
		removed := map[string]bool{}
		for _, n := range rec.Removed {
			removed[n] = true
		}
		for _, rr := range rec.Roles {
			if !held[rr.Name] && !removed[rr.Name] {
				// not held by the old agent and not removed by the take-over
				// itself: the user revoked it in between
				p.Warnings = append(p.Warnings, fmt.Sprintf("%s was revoked from %s after the first try: it is not given to %s (if %s already has it from the first try, remove it with `agentctl unbind %s %s`)", rr.Name, old.Name, p.New, p.New, p.New, rr.Name))
				continue
			}
			if rr.Expires != nil && !rr.Expires.After(time.Now()) {
				p.Warnings = append(p.Warnings, fmt.Sprintf("the binding of %s to %s had expired: it is not bound again", old.Name, rr.Name))
				continue
			}
			delete(held, rr.Name)
			roles = append(roles, takeRole{Name: rr.Name, Module: rr.Module, Expires: rr.Expires})
		}
		for n := range held {
			p.Warnings = append(p.Warnings, fmt.Sprintf("%s is bound to %s now but was not in the first plan: it is not given to %s", n, old.Name, p.New))
		}
	} else {
		for _, b := range st.BindingsForAgent(old.ID) {
			r := st.RoleByID(b.RoleID)
			if r == nil {
				p.Warnings = append(p.Warnings, "a binding of "+old.Name+" points to a role that no longer exists: it is not bound again")
				continue
			}
			if b.ExpiresAt != nil && b.Expired(time.Now()) {
				p.Warnings = append(p.Warnings, fmt.Sprintf("the binding of %s to %s has expired: it is not bound again", old.Name, r.Name))
				continue
			}
			roles = append(roles, takeRole{Name: r.Name, Module: r.Module, Expires: b.ExpiresAt})
		}
	}
	p.roles = roles
	for _, tr := range roles {
		if err := a.RequireModuleOn(tr.Module); err != nil {
			fail("%v", err)
			continue
		}
		m, err := a.Module(tr.Module)
		if err != nil {
			fail("role %s: %v", tr.Name, err)
			continue
		}
		if c := a.CheckModule(ctx, st, tr.Module, m); c.Status == CheckFail {
			fail("the %s account cannot be reached (%s): %s", tr.Module, c.Message, c.Hint)
		}
		acct := ""
		if v := fmt.Sprint(a.Env(tr.Module, st).Config["project"]); v != "" && v != "<nil>" {
			acct = " on " + v
		}
		roleLines = append(roleLines, fmt.Sprintf("%s%s", tr.Name, acct))
	}
	// sandbox and sign-in of the new AI
	if len(p.Errors) == 0 || p.NewKind != "" {
		if _, _, needs, err := a.preflightManaged(p.NewKind, old.Runtime.Type, a.takeOverImage(old, p.NewKind), spec, st.Secrets, false); err != nil {
			fail("%v", err)
		} else {
			if needs.Image != nil {
				p.Warnings = append(p.Warnings, "the sandbox image is built on first start (this can take a few minutes)")
			}
			if needs.Listener {
				fail("managed agents in docker need the network listener: run `agentctl config set control.listen :7443` and `agentctl serve`")
			}
		}
	}
	if err := a.CheckCommandRefs(spec.Commands); err != nil {
		fail("%v", err)
	}
	if len(old.Runtime.Env) > 0 {
		p.Warnings = append(p.Warnings, fmt.Sprintf("%s has %d environment variable(s) of its own; they are not copied (they may hold keys): set them on %s if they are needed", old.Name, len(old.Runtime.Env), p.New))
	}
	// the note, from the run records
	oldDir := a.WS.LocalPath("agents", old.ID)
	note, runs := a.buildNote(oldDir, old, st)
	if o.Summarize != nil && len(note) < NoteMax-200 {
		note = addSummary(ctx, note, o.Summarize)
	}
	p.Note, p.Runs = note, runs
	// transcripts to read
	shared, n := a.SharedTranscripts(oldDir)
	p.Transcripts = shared
	if o.WithPredecessors {
		for _, g := range st.SourcesOf(old.ID) {
			v := a.grantView(st, g)
			p.Predecessors = append(p.Predecessors, v.Source)
		}
	} else if len(st.SourcesOf(old.ID)) > 0 {
		p.Warnings = append(p.Warnings, fmt.Sprintf("%s could read the transcripts of %d earlier agent(s); %s will not unless you agree (--with-predecessors)", old.Name, len(st.SourcesOf(old.ID)), p.New))
	}
	// review
	ai := kindLabel(p.NewKind)
	if p.NewKind != old.Kind {
		ai += " (was " + kindLabel(old.Kind) + ")"
	}
	if spec.Schedule != nil {
		p.ScheduleWords, p.SessionText = ScheduleWords(spec.Schedule), SessionNote(spec.Schedule)
	}
	if spec.Access != "" {
		p.AccessText = spec.Access
		if len(spec.Commands) > 0 {
			p.AccessText = accessText(p.NewKind)
		}
	}
	for _, r := range spec.Commands {
		if sets, err := a.ModuleCommandSets(r.Module); err == nil {
			if cs, ok := setByID(sets, r.Set); ok {
				p.Commands = append(p.Commands, PlanCommandSet{Module: r.Module, Label: ModuleLabel(r.Module), ID: cs.ID, Title: cs.Title, Warning: cs.Warning, Commands: setLines(cs)})
			}
		}
	}
	if spec.Schedule != nil {
		pa := &PlanAlerts{Source: "your defaults from Settings"}
		if spec.Alerts != nil && !spec.Alerts.Empty() {
			pa.Source = "same as " + old.Name
		}
		for _, lv := range RulesFor(st, &model.Agent{Managed: &model.ManagedSpec{Alerts: spec.Alerts}}).Levels {
			pa.Rows = append(pa.Rows, PlanAlertRow{Level: lv.Level, Text: lv.Text})
		}
		p.Alerts = pa
	}
	add := func(l, v string) { p.Lines = append(p.Lines, ReviewLine{l, v}) }
	add("name", p.New)
	add("AI", ai)
	add("instructions", "same as "+old.Name)
	if spec.Access != "" {
		add("access", spec.Access)
	}
	if len(roleLines) == 0 {
		add("roles", "none bound")
	}
	for _, r := range roleLines {
		add("role", r+" · same role, its own login")
	}
	if len(spec.Commands) > 0 {
		var c []string
		for _, r := range spec.Commands {
			c = append(c, r.String())
		}
		add("commands", strings.Join(c, ", ")+" · same")
	}
	if spec.Schedule != nil {
		add("schedule", describeSchedule(spec.Schedule)+" · same, and it does not run early")
	} else {
		add("schedule", "on demand · same")
	}
	if spec.Alerts != nil && !spec.Alerts.Empty() {
		add("alerts", "same rules")
	}
	runWord := "runs"
	if runs == 1 {
		runWord = "run"
	}
	add("starts with", fmt.Sprintf("a handover note from the last %d %s", runs, runWord))
	read := fmt.Sprintf("all %d transcript(s) of %s, read-only. They can include command output and names.", shared, old.Name)
	if shared < n {
		read = fmt.Sprintf("the newest %d of %d transcripts of %s, read-only (the rest is over the size limit). They can include command output and names.", shared, n, old.Name)
	}
	if len(p.Predecessors) > 0 {
		read += " Also those of " + strings.Join(p.Predecessors, ", ") + "."
	}
	add("can read", read)
	add("keep running", map[bool]string{true: "on", false: "off"}[old.Managed.KeepsRunning()]+" · same")
	oldWord := "stopped and kept; its cloud access is removed"
	if p.Running {
		oldWord = "running now: it is stopped first, then kept; its cloud access is removed"
	}
	add("old agent", oldWord)
	// steps
	p.Steps = []string{
		fmt.Sprintf("Check the roles, the account, the sandbox and the sign-in for %s", ai),
		fmt.Sprintf("Create %s and give it the roles", p.New),
		fmt.Sprintf("Stop %s", old.Name),
		"Write the handover note, share the transcripts",
		fmt.Sprintf("Remove the access of %s", old.Name),
		fmt.Sprintf("Start %s", p.New),
	}
	if p.Resume {
		p.Warnings = append(p.Warnings, p.New+" exists from an earlier try: this carries on with it")
	}
	p.Warnings = append(p.Warnings, WarnTranscripts)
	p.fp = fmt.Sprintf("%s|%s|%s|%s|%v|%d", p.Old, p.New, p.NewKind, strings.Join(roleLines, ","), o.WithPredecessors, len(p.Errors))
	return p, nil
}

// agentLooksUnfinished: an agent a take-over made that never ran (no
// transcripts), so a retry reuses it rather than counting up.
func (a *App) agentLooksUnfinished(st *model.State, ag *model.Agent) bool {
	return transcript.Count(a.WS.LocalPath("agents", ag.ID)) == 0
}

func describeSchedule(s *model.Schedule) string {
	if s.Every != "" {
		return "every " + strings.TrimSpace(strings.TrimPrefix(s.Every, "every "))
	}
	if s.At != "" {
		return "daily at " + s.At
	}
	return "scheduled"
}

// takeOverSpec is the new agent's spec: the old one's instructions, access,
// schedule, command sets and alert rules. Model, provider, base URL and extra
// arguments are the old AI's, so they are copied only when the AI stays. Keep
// running starts off; Execute turns it to the old setting just before the start.
func (a *App) takeOverSpec(old *model.Agent, kind string) model.ManagedSpec {
	o := old.Managed
	s := model.ManagedSpec{Task: o.Task, Access: o.Access, NoRestart: true}
	if o.Schedule != nil {
		c := *o.Schedule
		s.Schedule = &c
	}
	s.Commands = append([]model.CommandRef(nil), o.Commands...)
	if o.Alerts != nil {
		c := *o.Alerts
		s.Alerts = &c
	}
	if kind == old.Kind {
		s.Provider, s.Model, s.BaseURL = o.Provider, o.Model, o.BaseURL
		s.ExtraArgs = append([]string(nil), o.ExtraArgs...)
	}
	s.Normalize()
	return s
}

func (a *App) takeOverImage(old *model.Agent, kind string) string {
	if old.Runtime.Type == "docker" && kind == old.Kind {
		return old.Runtime.Image
	}
	return ""
}

// ---------- the note ----------

var (
	spaceRe = regexp.MustCompile(`\s+`)
	absPath = regexp.MustCompile(`(?:[A-Za-z]:\\|/)(?:[\w.@+\-]+[/\\])+[\w.@+\-]*`)
)

// noteField makes one record field safe to put in the note: redacted, control
// characters removed (the terminal and the prompt never see them), one line,
// angle brackets turned into look-alikes (so it cannot close the data tag),
// the old agent's and the workspace's host paths replaced, cut to max bytes.
func (a *App) noteField(s string, max int, hide []string) string {
	s = (*transcript.Redactor)(nil).Redact(s)
	for _, h := range hide {
		if h != "" {
			s = strings.ReplaceAll(s, h, "[path]")
		}
	}
	s = absPathInAgentFolders(s)
	s = transcript.SafeText(s)
	s = strings.NewReplacer("<", "‹", ">", "›", "\\x0a", " ").Replace(s)
	s = strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
	if len(s) > max {
		cut := max
		for cut > 0 && cut < len(s) && s[cut]&0xC0 == 0x80 {
			cut--
		}
		s = s[:cut] + "…"
	}
	return s
}

// absPathInAgentFolders replaces any path through an agentctl state folder
// (".agentctl/agents/ID/...") whatever the prefix, so a path of the old agent
// never reaches the new one.
func absPathInAgentFolders(s string) string {
	return absPath.ReplaceAllStringFunc(s, func(m string) string {
		if strings.Contains(m, ".agentctl") || strings.Contains(m, "/credentials") || strings.Contains(m, `\credentials`) {
			return "[path]"
		}
		return m
	})
}

// buildNote writes the plain handover note from the old agent's run records.
// Fields are bounded and cleaned one by one; the whole is at most NoteMax.
func (a *App) buildNote(oldDir string, old *model.Agent, st *model.State) (string, int) {
	hide := []string{oldDir, filepath.ToSlash(oldDir), a.WS.LocalPath(), filepath.ToSlash(a.WS.LocalPath()), a.WS.Dir}
	metas := transcript.Recent(oldDir, noteRuns)
	var b strings.Builder
	line := func(f string, args ...any) { fmt.Fprintf(&b, f+"\n", args...) }
	line("Handover note, written by agentctl from the run records of %s (not by the agent).", a.noteField(old.Name, 60, nil))
	line("AI: %s. Access: %s.", kindLabel(old.Kind), old.Managed.Access)
	if old.Managed.Schedule != nil {
		line("Schedule: %s.", describeSchedule(old.Managed.Schedule))
	}
	if t := a.noteField(old.Managed.Task, 400, hide); t != "" {
		line("Task it was given: %s", t)
	}
	if len(metas) == 0 {
		line("There are no run records.")
		return b.String(), 0
	}
	last := metas[0]
	line("Last run: %s, %s, level %s.", last.Start.UTC().Format("2006-01-02 15:04Z"), a.noteField(last.Status, 20, nil), a.noteField(orDash(last.Level), 12, nil))
	if t, _ := transcript.LastReply(oldDir); t != "" {
		line("Last result: %s", a.noteField(transcript.Summarize(t), noteField, hide))
	} else if last.Summary != "" {
		line("Last result: %s", a.noteField(last.Summary, noteField, hide))
	}
	// open problem: the newest run that was not ok, if no ok run came after it
	for _, m := range metas {
		if m.Status == transcript.StatusCompleted && m.Level == transcript.LevelOK {
			break
		}
		if m.Status == transcript.StatusSkipped {
			continue
		}
		if m.Level == transcript.LevelWarning || m.Level == transcript.LevelAlert || m.Status == transcript.StatusFailed {
			line("Open problem (since %s, level %s): %s", m.Start.UTC().Format("2006-01-02 15:04Z"), a.noteField(m.LevelOrStatus(), 12, nil), a.noteField(orDash(m.Summary), noteField, hide))
			break
		}
	}
	// last commands: tool calls of the newest runs
	var cmds []string
	for _, m := range metas {
		if len(cmds) >= noteCommands {
			break
		}
		_, evs, err := transcript.Read(oldDir, m.ID)
		if err != nil {
			continue
		}
		for i := len(evs) - 1; i >= 0 && len(cmds) < noteCommands; i-- {
			if evs[i].Type == transcript.EvTool {
				cmds = append(cmds, a.noteField(evs[i].Name, 40, nil)+" "+a.noteField(evs[i].Text, noteCommandLen, hide))
			}
		}
	}
	if len(cmds) > 0 {
		line("Last commands it ran (newest first):")
		for _, c := range cmds {
			line("- %s", c)
		}
	}
	line("Recent runs (newest first):")
	for _, m := range metas {
		line("- %s %s %s: %s", m.Start.UTC().Format("01-02 15:04Z"), a.noteField(m.Kind, 10, nil), a.noteField(m.LevelOrStatus(), 12, nil), a.noteField(orDash(m.Summary), 100, hide))
		if b.Len() > NoteMax-150 {
			break
		}
	}
	out := b.String()
	if len(out) > NoteMax {
		out = out[:NoteMax-1]
		for len(out) > 0 && out[len(out)-1]&0xC0 == 0x80 {
			out = out[:len(out)-1]
		}
	}
	return out, len(metas)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// addSummary asks fn for a short summary of the plain note and appends it,
// marked as written by an AI. It never fails the take-over.
func addSummary(ctx context.Context, plain string, fn func(context.Context, string) (string, error)) string {
	ctx, cancel := context.WithTimeout(ctx, SummaryWait)
	defer cancel()
	type res struct {
		s   string
		err error
	}
	ch := make(chan res, 1)
	go func() {
		s, err := fn(ctx, plain)
		ch <- res{s, err}
	}()
	select {
	case <-ctx.Done():
		return plain
	case r := <-ch:
		if r.err != nil {
			return plain
		}
		s := cleanSummary(r.s)
		if s == "" || len(plain)+len(s)+60 > NoteMax {
			return plain
		}
		return plain + "AI summary (written by a model from the note above, may be wrong): " + s + "\n"
	}
}

func cleanSummary(s string) string {
	s = (*transcript.Redactor)(nil).Redact(s)
	s = transcript.SafeText(s)
	s = strings.NewReplacer("<", "‹", ">", "›").Replace(s)
	s = strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
	if len(s) > summaryMax {
		s = s[:summaryMax]
		for len(s) > 0 && s[len(s)-1]&0xC0 == 0x80 {
			s = s[:len(s)-1]
		}
	}
	return s
}

// takeOverHook is a test seam: it runs right before the last check.
var takeOverHook func()

// ---------- the record of the first attempt, and the lock ----------

// The record of the first attempt lives in the encrypted state
// (State.TakeOvers), not in a folder an old local agent can write: a retry
// gives only the roles recorded there, and an old agent cannot add one.

func (a *App) readTakeOver(oldID string) *model.TakeOverRecord {
	st, err := a.Load()
	if err != nil {
		return nil
	}
	return st.TakeOverOf(oldID)
}

func (a *App) writeTakeOver(r model.TakeOverRecord) error {
	return a.WS.Update(func(st *model.State) error {
		st.SetTakeOver(&r)
		st.Log(a.Actor(), "agent.takeover.plan", r.New, fmt.Sprintf("from=%s roles=%d", r.Old, len(r.Roles)))
		return nil
	})
}

func (a *App) dropTakeOver(oldID string) {
	_ = a.WS.Update(func(st *model.State) error { st.DropTakeOver(oldID); return nil })
}

func toRecordRoles(rs []takeRole) []model.TakeOverRole {
	var out []model.TakeOverRole
	for _, r := range rs {
		out = append(out, model.TakeOverRole{Name: r.Name, Module: r.Module, Expires: r.Expires})
	}
	return out
}

// ---------- execute ----------

// TakeOverExecute runs the reviewed plan. The plan is built again and refused
// if it changed since it was shown. Two take-overs from one agent are locked:
// the second says who is doing it. Every step can be repeated: a retry finds
// the new agent by its label, and the roles of the first attempt in the record,
// and carries on. A failure says which side is usable.
//
// Order: create the new agent and bind its roles, stop the old agent, only
// then take the snapshot (last start, last result, the note) and share the
// transcripts, remove the old agent's access, and right before the start check
// again, under the old agent's lock, that nobody started it: never both run.
func (a *App) TakeOverExecute(ctx context.Context, p *TakeOverPlan, progress func(PlanProgress)) (*PlanResult, error) {
	if p == nil {
		return nil, errors.New("there is no take-over to run")
	}
	if progress == nil {
		progress = func(PlanProgress) {}
	}
	res := &PlanResult{Agent: p.New}
	start := time.Now()
	run := func(i int) {
		progress(PlanProgress{Index: i, Step: p.Steps[i], State: StepRunning, Elapsed: time.Since(start)})
	}
	done := func(i int) {
		res.Created = append(res.Created, p.Steps[i])
		progress(PlanProgress{Index: i, Step: p.Steps[i], State: StepDone, Elapsed: time.Since(start)})
	}
	failed := func(i int, err error) (*PlanResult, error) {
		res.Failed, res.Err = p.Steps[i], err
		progress(PlanProgress{Index: i, Step: p.Steps[i], State: StepFailed, Elapsed: time.Since(start)})
		return res, err
	}
	st0, err := a.Load()
	if err != nil {
		return nil, err
	}
	old0, err := st0.Agent(p.Old)
	if err != nil {
		return nil, err
	}
	// one take-over from this agent at a time
	unlockTake, err := a.lockWait("takeover-"+old0.ID+".lock", time.Second)
	if err != nil {
		who := ""
		if r := a.readTakeOver(old0.ID); r != nil {
			who = fmt.Sprintf(" (started by %s at %s, making %s)", r.By, r.At.Local().Format("15:04"), r.New)
		}
		return nil, fmt.Errorf("another take-over from %s is running%s: wait for it, then look at the result", p.Old, who)
	}
	defer unlockTake()

	// 0: check (again: it may have changed since the review)
	run(0)
	cur, err := a.TakeOver(ctx, p.Old, p.opts)
	if err != nil {
		return failed(0, err)
	}
	if cur.fp != p.fp {
		return failed(0, errors.New("the take-over changed since it was shown; review it again"))
	}
	if len(cur.Errors) > 0 {
		return failed(0, fmt.Errorf("%s. %s is unchanged and nothing was created", cur.Errors[0], p.Old))
	}
	p = cur
	done(0)
	st, err := a.Load()
	if err != nil {
		return failed(1, err)
	}
	old, err := st.Agent(p.Old)
	if err != nil {
		return failed(1, err)
	}
	oldDir := a.WS.LocalPath("agents", old.ID)
	oldKeeps := old.Managed.KeepsRunning()
	if rec := a.readTakeOver(old.ID); rec == nil || rec.New != p.New || !p.Resume {
		if err := a.writeTakeOver(model.TakeOverRecord{OldID: old.ID, Old: p.Old, New: p.New, Kind: p.NewKind, Roles: toRecordRoles(p.roles), By: a.Actor(), At: time.Now().UTC(), Pred: p.opts.WithPredecessors}); err != nil {
			return failed(1, fmt.Errorf("remember the plan: %w", err))
		}
	}
	startOld := fmt.Sprintf("%s is the usable side: `agentctl agent start %s` starts it again", p.Old, p.Old)

	// 1: create and bind
	run(1)
	if _, err := st.Agent(p.New); err != nil {
		spec := a.takeOverSpec(old, p.NewKind)
		labels := map[string]string{}
		for k, v := range old.Labels {
			labels[k] = v
		}
		labels[TakeOverLabel] = old.Name
		rt := old.Runtime
		rt.Handle, rt.Env, rt.Image = "", nil, a.takeOverImage(old, p.NewKind)
		if _, err := a.CreateAgent(CreateAgentOpts{Name: p.New, Kind: p.NewKind, Description: old.Description, Runtime: rt, Labels: labels, Managed: &spec}); err != nil {
			return failed(1, fmt.Errorf("create %s: %w. %s is unchanged and still the usable one", p.New, err, p.Old))
		}
		res.Notes = append(res.Notes, "created "+p.New)
	}
	st, _ = a.Load()
	newID := st.AgentByIDName(p.New)
	for _, tr := range p.roles {
		r, err := st.Role(tr.Name)
		if err != nil {
			return failed(1, fmt.Errorf("role %s: %w. %s is unchanged and still the usable one", tr.Name, err, p.Old))
		}
		if st.Binding(newID, r.ID) != nil {
			continue
		}
		if _, err := a.BindExpiring(p.New, r.Name, "", tr.Expires); err != nil {
			return failed(1, fmt.Errorf("give %s the role %s: %w. %s is unchanged and still the usable one; %s has the roles done so far and is not started. Run the take-over again to carry on", p.New, r.Name, err, p.Old, p.New))
		}
	}
	done(1)

	// 2: the old agent is stopped, its wish cleared, before anything is copied
	run(2)
	if err := a.StopAgent(p.Old); err != nil {
		return failed(2, fmt.Errorf("stop %s: %w. %s is not started and nothing was shared. %s may still be running: stop it with `agentctl agent stop %s`, then run the take-over again", p.Old, err, p.New, p.Old, p.Old))
	}
	if st2, e := a.Load(); e == nil {
		if o2, e := st2.Agent(p.Old); e == nil && a.agentRunning(o2) {
			return failed(2, fmt.Errorf("%s is still running after the stop. %s is not started, so only one agent runs. Stop %s by hand, then run the take-over again", p.Old, p.New, p.Old))
		}
	}
	done(2)

	// 3: snapshot, note, schedule memory, grants
	run(3)
	st, _ = a.Load()
	nw, err := st.Agent(p.New)
	if err != nil {
		return failed(3, err)
	}
	newDir, err := a.WS.AgentDir(nw.ID)
	if err != nil {
		return failed(3, err)
	}
	mode := fileModeFor(nw)
	if transcript.Count(newDir) == 0 { // never ran: the note is still to be told
		note, _ := a.buildNote(oldDir, old, st)
		if p.opts.Summarize != nil && len(note) < NoteMax-200 {
			note = addSummary(ctx, note, p.opts.Summarize)
		}
		prev, _ := transcript.LastReply(oldDir)
		h := agentrun.Handover{From: old.Name, Note: note, Previous: a.noteField(prev, 2000, []string{oldDir, a.WS.Dir})}
		if err := agentrun.WriteHandover(newDir, h, mode); err != nil {
			return failed(3, fmt.Errorf("write the handover note: %w. %s; %s is not started", err, startOld, p.New))
		}
	}
	if err := agentrun.CarrySchedule(newDir, agentrun.ReadLastStart(oldDir), agentrun.ReadLastOccurrence(oldDir)); err != nil {
		res.Notes = append(res.Notes, "the last start could not be carried over, so the schedule may run once at the start: "+err.Error())
	}
	err = a.WS.Update(func(s *model.State) error {
		if err := a.grantIn(s, p.New, p.Old); err != nil {
			return err
		}
		if p.opts.WithPredecessors {
			for _, g := range s.SourcesOf(old.ID) {
				if s.Grant(nw.ID, g.Source) != nil || g.Source == nw.ID {
					continue
				}
				c := *g
				c.ID, c.Reader, c.At, c.By = model.NewID("tg"), nw.ID, time.Now().UTC(), a.Actor()
				s.Readers = append(s.Readers, &c)
				s.Log(a.Actor(), "transcripts.grant", nw.Name, "may read the transcripts of "+a.grantView(s, &c).Source+" (a predecessor of "+old.Name+")")
			}
		}
		return nil
	})
	if err != nil {
		return failed(3, fmt.Errorf("share the transcripts: %w. %s; %s is not started", err, startOld, p.New))
	}
	done(3)

	// 4: the old agent's access
	run(4)
	st, _ = a.Load()
	var unbindFailed []string
	for _, b := range st.BindingsForAgent(old.ID) {
		r := st.RoleByID(b.RoleID)
		if r == nil {
			continue
		}
		mark := func(st *model.State, ag *model.Agent, rr *model.Role) {
			if rec := st.TakeOverOf(ag.ID); rec != nil {
				rec.Removed = append(rec.Removed, rr.Name)
			}
		}
		if err := a.unbindWith(p.Old, r.Name, ModeDelete, mark); err != nil {
			unbindFailed = append(unbindFailed, fmt.Sprintf("%s (%v)", r.Name, err))
		}
	}
	if len(unbindFailed) > 0 {
		res.Notes = append(res.Notes, p.Old+" still has access through: "+strings.Join(unbindFailed, "; ")+". It is stopped. Remove it with `agentctl unbind "+p.Old+" ROLE`")
	}
	done(4)

	// 5: nobody started the old agent meanwhile; keep running as before; start
	run(5)
	if takeOverHook != nil {
		takeOverHook()
	}
	unlockOld, err := a.lockWait(keepLockName(old.ID), keepLockWait)
	if err != nil {
		return failed(5, fmt.Errorf("%s is being started or stopped by someone else right now. %s is not started so that never both run. Run the take-over again in a moment", p.Old, p.New))
	}
	defer unlockOld()
	if st5, e := a.Load(); e == nil {
		if o5, e := st5.Agent(p.Old); e == nil {
			if k := a.readKeep(old.ID); a.agentRunning(o5) || (k != nil && k.Want) {
				return failed(5, fmt.Errorf("%s was started again by someone (it is running or wished) while this ran. %s is not started so that never both run. Stop %s (`agentctl agent stop %s`) and run the take-over again, or keep %s and delete %s", p.Old, p.New, p.Old, p.Old, p.Old, p.New))
			}
		}
	}
	if st3, e := a.Load(); e == nil {
		if n3, e := st3.Agent(p.New); e == nil && a.agentRunning(n3) {
			a.dropTakeOver(old.ID)
			done(5)
			return res, nil
		}
	}
	if err := a.SetKeepRunning(p.New, oldKeeps); err != nil {
		return failed(5, fmt.Errorf("%w. %s is stopped and has no access; %s is ready: `agentctl agent start %s`", err, p.Old, p.New, p.New))
	}
	if _, err := a.StartAgent(p.New); err != nil {
		return failed(5, fmt.Errorf("start %s: %w. %s is stopped and has no access; %s is ready: fix that and run `agentctl agent start %s` (or run the take-over again)", p.New, err, p.Old, p.New, p.New))
	}
	_ = a.WS.Update(func(s *model.State) error {
		s.Log(a.Actor(), "agent.takeover", p.New, "from="+p.Old)
		return nil
	})
	a.dropTakeOver(old.ID)
	done(5)
	return res, nil
}

func fileModeFor(ag *model.Agent) os.FileMode {
	if ag.Runtime.Type == "docker" {
		return 0o644
	}
	return 0o600
}
