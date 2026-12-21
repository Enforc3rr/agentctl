// Package transcript records what a managed agent does in each turn, as it
// happens, in plain files in the agent's folder: transcripts/<run id>.jsonl
// (one event per line) and transcripts/<run id>.meta.json (the index entry:
// kind, times, status, level, tokens, a one-line summary). Each run has its own
// meta file so the supervisor (writing) and the CLI (reading, deleting) never
// rewrite one shared file. Nothing here is pruned automatically.
//
// Recording never fails a turn: errors go to the log callback. Text is
// redacted (see Redactor) before it is written. It must not import app or
// workspace.
package transcript

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Kinds of run.
const (
	KindSchedule = "schedule"
	KindChat     = "chat"
	KindTask     = "task"
)

// Statuses of a run.
const (
	StatusRunning     = "running"
	StatusCompleted   = "completed"
	StatusFailed      = "failed"
	StatusSkipped     = "skipped"
	StatusInterrupted = "interrupted"
)

// Levels a scheduled run reports.
const (
	LevelOK      = "ok"
	LevelWarning = "warning"
	LevelAlert   = "alert"
	LevelUnknown = "unknown"
)

// Event types.
const (
	EvPrompt = "prompt"
	EvText   = "text"
	EvTool   = "tool"
	EvResult = "result"
	EvDenied = "denied"
	EvReply  = "reply"
	EvError  = "error"
	EvNote   = "note"
)

// Caps. A tool result longer than MaxResult is cut with a note; other text is
// cut at MaxText so one runaway line cannot fill the disk.
const (
	MaxResult = 64 << 10
	MaxText   = 256 << 10
	maxLine   = 2 << 20
)

// StaleAfter is how long a run may show no sign of life before a reader calls
// it interrupted although no supervisor said so (the supervisor itself marks
// leftovers at start).
const StaleAfter = 75 * time.Minute

// Event is one line of a transcript.
type Event struct {
	T    time.Time `json:"t"`
	Type string    `json:"type"`
	Name string    `json:"name,omitempty"` // tool name
	ID   string    `json:"id,omitempty"`   // tool call id
	Text string    `json:"text,omitempty"`
	// Error marks an error result.
	Error bool `json:"error,omitempty"`
	// Cut says Text was shortened.
	Cut bool `json:"cut,omitempty"`
}

// Meta is the index entry of a run.
type Meta struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`
	Trigger string    `json:"trigger,omitempty"` // schedule runs: timer or manual
	Start   time.Time `json:"start"`
	End     time.Time `json:"end,omitzero"`
	Status  string    `json:"status"`
	Level   string    `json:"level,omitempty"`
	Tokens  int       `json:"tokens,omitempty"`
	Summary string    `json:"summary,omitempty"`
	Session string    `json:"session,omitempty"`
}

// Took is how long the run lasted (0 while running or skipped).
func (m Meta) Took() time.Duration {
	if m.End.IsZero() || m.Status == StatusSkipped {
		return 0
	}
	return m.End.Sub(m.Start)
}

// DirName is the folder inside the agent's folder.
const DirName = "transcripts"

// Dir is the transcripts folder of an agent folder.
func Dir(agentDir string) string { return filepath.Join(agentDir, DirName) }

var idRe = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[0-9a-f]{6}$`)

// ValidID reports whether id looks like a run id this package made. Run ids
// given by a user must pass it before they reach a file path.
func ValidID(id string) bool { return idRe.MatchString(id) }

// nextID makes ids that sort in creation order: the time to the second, then
// the millisecond, then random characters. Two ids of one recorder never share
// a millisecond (the later is moved forward).
func (r *Recorder) nextID(now time.Time) (string, time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now = now.UTC().Truncate(time.Millisecond)
	if !now.After(r.lastID) {
		now = r.lastID.Add(time.Millisecond)
	}
	r.lastID = now
	var b [2]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s-%03x%s", now.Format("20060102T150405Z"), now.Nanosecond()/1e6, hex.EncodeToString(b[:])[:3]), now
}

// Recorder writes the runs of one agent.
type Recorder struct {
	dir     string
	secrets func() []string
	logf    func(format string, args ...any)
	now     func() time.Time

	mu     sync.Mutex
	warned bool
	lastID time.Time
}

// NewRecorder returns a recorder for the agent folder. secrets returns the
// values to redact (read at each run: a token may rotate); log may be nil.
func NewRecorder(agentDir string, secrets func() []string, log func(string, ...any)) *Recorder {
	return &Recorder{dir: Dir(agentDir), secrets: secrets, logf: log, now: time.Now}
}

// SetClock replaces the clock (tests).
func (r *Recorder) SetClock(now func() time.Time) { r.now = now }

func (r *Recorder) warn(err error) {
	r.mu.Lock()
	first := !r.warned
	r.warned = true
	r.mu.Unlock()
	if first && r.logf != nil {
		r.logf("transcripts: cannot record (the turn continues): %v", err)
	}
}

func (r *Recorder) ensureDir() error {
	if fi, err := os.Lstat(r.dir); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return errors.New("the transcripts folder is a symlink")
	}
	return os.MkdirAll(r.dir, 0o700)
}

func (r *Recorder) redactor() *Redactor {
	var s []string
	if r.secrets != nil {
		s = r.secrets()
	}
	return NewRedactor(s...)
}

// Begin starts a run. It always returns a usable Run; when the files cannot be
// created the run records nothing.
func (r *Recorder) Begin(kind, trigger string) *Run {
	id, now := r.nextID(r.now())
	u := &Run{rec: r, red: r.redactor(), meta: Meta{ID: id, Kind: kind, Trigger: trigger, Start: now, Status: StatusRunning}}
	if err := r.ensureDir(); err != nil {
		r.warn(err)
		return u
	}
	f, err := os.OpenFile(filepath.Join(r.dir, u.meta.ID+".jsonl"), os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0o600)
	if err != nil {
		r.warn(err)
		return u
	}
	u.f = f
	u.writeMeta()
	return u
}

// Skipped records a tick that did not run, with the reason (no transcript).
func (r *Recorder) Skipped(summary string) {
	id, now := r.nextID(r.now())
	u := &Run{rec: r, meta: Meta{ID: id, Kind: KindSchedule, Trigger: "timer", Start: now, End: now, Status: StatusSkipped, Summary: summary}}
	if err := r.ensureDir(); err != nil {
		r.warn(err)
		return
	}
	u.writeMeta()
}

// SweepInterrupted marks the runs a dead supervisor left as running. Call it
// once when a supervisor starts (there is one per agent).
func (r *Recorder) SweepInterrupted() {
	for _, m := range readAllMeta(r.dir) {
		if m.Status != StatusRunning {
			continue
		}
		end := m.Start
		if fi, err := os.Stat(filepath.Join(r.dir, m.ID+".jsonl")); err == nil && fi.ModTime().After(end) {
			end = fi.ModTime().UTC()
		}
		m.Status, m.End = StatusInterrupted, end
		u := &Run{rec: r, meta: m}
		u.writeMeta()
	}
}

// Run is one recorded turn. All methods are safe on a nil Run and from
// several goroutines.
type Run struct {
	rec  *Recorder
	red  *Redactor
	mu   sync.Mutex
	f    *os.File
	meta Meta
	done bool
}

// ID is the run id.
func (u *Run) ID() string {
	if u == nil {
		return ""
	}
	return u.meta.ID
}

func (u *Run) writeMeta() {
	b, err := json.Marshal(u.meta)
	if err == nil {
		err = writeAtomic(filepath.Join(u.rec.dir, u.meta.ID+".meta.json"), append(b, '\n'))
	}
	if err != nil {
		u.rec.warn(err)
	}
}

func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func cutText(s string, max int) (string, bool) {
	if len(s) <= max {
		return s, false
	}
	n := max
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + fmt.Sprintf("\n[... cut: %d bytes more]", len(s)-n), true
}

// Event writes one event at once (a crash keeps everything before it).
func (u *Run) Event(e Event) {
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.f == nil || u.done {
		return
	}
	if e.T.IsZero() {
		e.T = u.rec.now()
	}
	e.T = e.T.UTC()
	max := MaxText
	if e.Type == EvResult {
		max = MaxResult
	}
	e.Text = u.red.Redact(e.Text)
	e.Name = u.red.Redact(e.Name)
	var cut bool
	if e.Text, cut = cutText(e.Text, max); cut {
		e.Cut = true
	}
	b, err := json.Marshal(e)
	if err != nil {
		u.rec.warn(err)
		return
	}
	if _, err := u.f.Write(append(b, '\n')); err != nil {
		u.rec.warn(err)
	}
}

// Prompt, Text, Tool, Result, Denied, Reply, Error and Note are shorthands.
func (u *Run) Prompt(text string) { u.Event(Event{Type: EvPrompt, Text: text}) }
func (u *Run) Text(text string)   { u.Event(Event{Type: EvText, Text: text}) }
func (u *Run) Reply(text string)  { u.Event(Event{Type: EvReply, Text: text}) }
func (u *Run) Error(text string)  { u.Event(Event{Type: EvError, Text: text}) }
func (u *Run) Note(text string)   { u.Event(Event{Type: EvNote, Text: text}) }

// Tool records a tool call: its name and input (a command, a JSON object).
func (u *Run) Tool(id, name, input string) {
	u.Event(Event{Type: EvTool, ID: id, Name: name, Text: input})
}

// Result records a tool's output.
func (u *Run) Result(id, text string, isErr bool) {
	u.Event(Event{Type: EvResult, ID: id, Text: text, Error: isErr})
}

// Denied records a tool call the agent was not allowed to make.
func (u *Run) Denied(id, name, why string) {
	u.Event(Event{Type: EvDenied, ID: id, Name: name, Text: why})
}

// SetSession records the CLI's session id (shown shortened by readers).
func (u *Run) SetSession(id string) {
	if u == nil || id == "" {
		return
	}
	u.mu.Lock()
	u.meta.Session = u.red.Redact(id)
	u.mu.Unlock()
}

// AddTokens adds to the token count the CLI reported.
func (u *Run) AddTokens(n int) {
	if u == nil || n <= 0 {
		return
	}
	u.mu.Lock()
	u.meta.Tokens += n
	u.mu.Unlock()
}

// End finishes the run: status, level (schedule runs) and a one-line summary.
func (u *Run) End(status, level, summary string) {
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.done || u.f == nil {
		return
	}
	u.done = true
	_ = u.f.Close()
	u.meta.End = u.rec.now().UTC()
	u.meta.Status, u.meta.Level = status, level
	s, _ := cutText(strings.Join(strings.Fields(u.red.Redact(summary)), " "), 160)
	u.meta.Summary = s
	u.writeMeta()
}

type ctxKey struct{}

// WithRun returns a context carrying the run, for the drivers.
func WithRun(ctx context.Context, u *Run) context.Context {
	return context.WithValue(ctx, ctxKey{}, u)
}

// FromContext returns the run in ctx, or nil (all Run methods accept nil).
func FromContext(ctx context.Context) *Run {
	u, _ := ctx.Value(ctxKey{}).(*Run)
	return u
}

// ---------- reading ----------

// ErrNoRun is returned when a run id does not exist.
var ErrNoRun = errors.New("no such run")

// regularIn opens nothing; it reports whether name in dir is a regular file
// (never a symlink: a transcripts folder an agent can write must not make a
// reader open other files).
func regular(path string) (os.FileInfo, bool) {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return nil, false
	}
	return fi, true
}

func readMeta(dir, id string) (Meta, bool) {
	p := filepath.Join(dir, id+".meta.json")
	fi, ok := regular(p)
	if !ok || fi.Size() > 64<<10 {
		return Meta{}, false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return Meta{}, false
	}
	var m Meta
	if json.Unmarshal(b, &m) != nil || m.ID != id || !ValidID(m.ID) {
		return Meta{}, false
	}
	if m.Status == StatusRunning {
		last := fi.ModTime()
		if j, ok := regular(filepath.Join(dir, id+".jsonl")); ok && j.ModTime().After(last) {
			last = j.ModTime()
		}
		if time.Since(last) > StaleAfter {
			m.Status, m.End = StatusInterrupted, last.UTC()
		}
	}
	return m, true
}

func ids(dir string) []string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if id, ok := strings.CutSuffix(e.Name(), ".meta.json"); ok && ValidID(id) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func readAllMeta(dir string) []Meta {
	var out []Meta
	for _, id := range ids(dir) {
		if m, ok := readMeta(dir, id); ok {
			out = append(out, m)
		}
	}
	return out
}

// List returns the newest runs first (all of them if limit <= 0).
func List(agentDir string, limit int) []Meta {
	dir := Dir(agentDir)
	all := ids(dir)
	var out []Meta
	for i := len(all) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		if m, ok := readMeta(dir, all[i]); ok {
			out = append(out, m)
		}
	}
	return out
}

// Count is the number of runs on disk.
func Count(agentDir string) int { return len(ids(Dir(agentDir))) }

// Latest is the newest run (ok false if none).
func Latest(agentDir string) (Meta, bool) {
	l := List(agentDir, 1)
	if len(l) == 0 {
		return Meta{}, false
	}
	return l[0], true
}

// Resolve turns a user's run reference ("last" or an id) into a valid id of an
// existing run.
func Resolve(agentDir, ref string) (string, error) {
	if ref == "" || ref == "last" {
		m, ok := Latest(agentDir)
		if !ok {
			return "", ErrNoRun
		}
		return m.ID, nil
	}
	if !ValidID(ref) {
		return "", fmt.Errorf("%q is not a run id (see `agentctl agent runs`)", ref)
	}
	if _, ok := readMeta(Dir(agentDir), ref); !ok {
		return "", fmt.Errorf("%w: %s", ErrNoRun, ref)
	}
	return ref, nil
}

// Neighbour is the id of the run before (dir < 0) or after (dir > 0) id, "" if none.
func Neighbour(agentDir, id string, dir int) string {
	all := ids(Dir(agentDir))
	i := sort.SearchStrings(all, id)
	if i >= len(all) || all[i] != id {
		return ""
	}
	if j := i + dir; j >= 0 && j < len(all) {
		return all[j]
	}
	return ""
}

// Read returns the index entry and the events of a run. A partial last line
// (the writer crashed) is ignored.
func Read(agentDir, id string) (Meta, []Event, error) {
	if !ValidID(id) {
		return Meta{}, nil, fmt.Errorf("%q is not a run id", id)
	}
	dir := Dir(agentDir)
	m, ok := readMeta(dir, id)
	if !ok {
		return Meta{}, nil, fmt.Errorf("%w: %s", ErrNoRun, id)
	}
	p := filepath.Join(dir, id+".jsonl")
	if _, ok := regular(p); !ok {
		return m, nil, nil // skipped runs have no events
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return m, nil, err
	}
	var evs []Event
	for _, line := range bytes.Split(b, []byte("\n")) {
		if len(line) == 0 || len(line) > maxLine {
			continue
		}
		var e Event
		if json.Unmarshal(line, &e) == nil && e.Type != "" {
			evs = append(evs, e)
		}
	}
	return m, evs, nil
}

// Delete removes one run (its events and index entry).
func Delete(agentDir, id string) error {
	if !ValidID(id) {
		return fmt.Errorf("%q is not a run id", id)
	}
	dir := Dir(agentDir)
	if _, ok := readMeta(dir, id); !ok {
		return fmt.Errorf("%w: %s", ErrNoRun, id)
	}
	_ = os.Remove(filepath.Join(dir, id+".jsonl"))
	return os.Remove(filepath.Join(dir, id+".meta.json"))
}

// DeleteAll removes every run and returns how many.
func DeleteAll(agentDir string) (int, error) {
	n := 0
	for _, id := range ids(Dir(agentDir)) {
		if err := Delete(agentDir, id); err == nil {
			n++
		} else if !errors.Is(err, ErrNoRun) {
			return n, err
		}
	}
	return n, nil
}

// LastReply is the final reply of the newest completed run of kind schedule,
// for the next fresh run to see ("" if none).
func LastReply(agentDir string) (text string, m Meta) {
	dir := Dir(agentDir)
	all := ids(dir)
	for i := len(all) - 1; i >= 0 && i >= len(all)-20; i-- {
		mm, ok := readMeta(dir, all[i])
		if !ok || mm.Kind != KindSchedule || mm.Status != StatusCompleted {
			continue
		}
		_, evs, err := Read(agentDir, mm.ID)
		if err != nil {
			continue
		}
		for j := len(evs) - 1; j >= 0; j-- {
			if evs[j].Type == EvReply {
				return evs[j].Text, mm
			}
		}
	}
	return "", Meta{}
}

var levelRe = regexp.MustCompile(`(?im)^[\s*_` + "`" + `>-]*LEVEL:\s*[*_` + "`" + `]*(ok|warning|alert)[*_` + "`" + `]*[\s.]*$`)

// ParseLevel finds the last "LEVEL: ok|warning|alert" line of a reply. A reply
// without one is "unknown", never "ok".
func ParseLevel(reply string) string {
	all := levelRe.FindAllStringSubmatch(reply, -1)
	if len(all) == 0 {
		return LevelUnknown
	}
	return strings.ToLower(all[len(all)-1][1])
}

// Summarize is the first line of a reply that is not the LEVEL line.
func Summarize(reply string) string {
	for _, l := range strings.Split(reply, "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !levelRe.MatchString(l) {
			return l
		}
	}
	return ""
}

// SafeText makes text from a transcript safe to print on a terminal: control
// characters other than newline and tab (an escape sequence in a tool's output
// could move the cursor or set the title) are shown as \xNN.
func SafeText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == ' ' || r == ' ' || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069):
			fmt.Fprintf(&b, `\x%02x`, r)
		case r == utf8.RuneError:
			b.WriteString("?")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// LevelOrStatus is what a list shows in its level column: the level of a
// completed run, else the status (failed, skipped, interrupted, running).
func (m Meta) LevelOrStatus() string {
	if m.Level != "" && m.Status == StatusCompleted {
		return m.Level
	}
	return m.Status
}

// FormatTokens shortens a token count: 950, 18.2k, 1.2M ("-" for none).
func FormatTokens(n int) string {
	switch {
	case n <= 0:
		return "-"
	case n < 1000:
		return fmt.Sprint(n)
	case n < 1_000_000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%.1fM", float64(n)/1e6)
}
