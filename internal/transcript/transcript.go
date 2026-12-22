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
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Enforc3rr/agentctl/internal/safefs"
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

var idRe = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[0-9a-f]{6}$`)

// ValidID reports whether id looks like a run id this package made. Run ids
// given by a user must pass it before they reach a file path.
func ValidID(id string) bool { return idRe.MatchString(id) }

// Dir is the transcripts folder of an agent folder (a path, for messages; all
// access goes through internal/safefs).
func Dir(agentDir string) string { return filepath.Join(agentDir, DirName) }

// Recorder writes the runs of one agent.
type Recorder struct {
	agentDir string
	secrets  func() []string
	logf     func(format string, args ...any)
	now      func() time.Time

	mu     sync.Mutex
	warned bool
	lastID time.Time
}

// NewRecorder returns a recorder for the agent folder. secrets returns the
// values to redact (read at each run: a token may rotate); log may be nil.
func NewRecorder(agentDir string, secrets func() []string, log func(string, ...any)) *Recorder {
	return &Recorder{agentDir: agentDir, secrets: secrets, logf: log, now: time.Now}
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

func (r *Recorder) redactor() *Redactor {
	var s []string
	if r.secrets != nil {
		s = r.secrets()
	}
	return NewRedactor(s...)
}

// openCreate opens the transcripts folder, making it (and the agent folder, if
// it is missing) when needed.
func (r *Recorder) openCreate() (*safefs.Dir, error) {
	if _, err := os.Lstat(r.agentDir); errors.Is(err, os.ErrNotExist) {
		_ = os.MkdirAll(r.agentDir, 0o700)
	}
	return safefs.OpenCreate(r.agentDir, DirName)
}

// Begin starts a run. It always returns a usable Run; when the files cannot be
// created the run records nothing.
func (r *Recorder) Begin(kind, trigger string) *Run {
	id, now := r.nextID(r.now())
	u := &Run{rec: r, red: r.redactor(), meta: Meta{ID: id, Kind: kind, Trigger: trigger, Start: now, Status: StatusRunning}}
	d, err := r.openCreate()
	if err != nil {
		r.warn(err)
		return u
	}
	defer d.Close()
	f, err := d.Create(id+".jsonl", 0o600)
	if err != nil {
		r.warn(err)
		return u
	}
	u.f = f
	u.writeMeta(d)
	return u
}

// Skipped records a tick that did not run, with the trigger that was skipped
// (timer or manual) and the reason (no transcript).
func (r *Recorder) Skipped(trigger, summary string) {
	id, now := r.nextID(r.now())
	u := &Run{rec: r, meta: Meta{ID: id, Kind: KindSchedule, Trigger: trigger, Start: now, End: now, Status: StatusSkipped, Summary: summary}}
	d, err := r.openCreate()
	if err != nil {
		r.warn(err)
		return
	}
	defer d.Close()
	u.writeMeta(d)
}

// SweepInterrupted marks the runs a dead supervisor left as running. Call it
// once when a supervisor starts (there is one per agent).
func (r *Recorder) SweepInterrupted() {
	d, err := safefs.Open(r.agentDir, DirName)
	if err != nil {
		return
	}
	defer d.Close()
	for _, m := range readAllMeta(d) {
		if m.Status != StatusRunning {
			continue
		}
		end := m.Start
		if fi, err := d.Lstat(m.ID + ".jsonl"); err == nil && fi.ModTime().After(end) {
			end = fi.ModTime().UTC()
		}
		m.Status, m.End = StatusInterrupted, end
		(&Run{rec: r, meta: m}).writeMeta(d)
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

func (u *Run) writeMeta(d *safefs.Dir) {
	b, err := json.Marshal(u.meta)
	if err == nil {
		err = d.WriteFile(u.meta.ID+".meta.json", append(b, '\n'), 0o600)
	}
	if err != nil {
		u.rec.warn(err)
	}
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

// Redact removes secrets from one string (a nil run returns it as it is).
func (u *Run) Redact(s string) string {
	if u == nil {
		return s
	}
	return u.red.Redact(s)
}

// RedactJSON decodes raw JSON, redacts every string in it (so a secret that
// needs JSON escaping is still found) and encodes it again. Text that is not
// JSON is redacted as it is.
func (u *Run) RedactJSON(raw string) string {
	if u == nil {
		return raw
	}
	return u.red.RedactJSON(raw)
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
	e.ID = u.red.Redact(e.ID)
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
	d, err := u.rec.openCreate()
	if err != nil {
		u.rec.warn(err)
		return
	}
	defer d.Close()
	u.writeMeta(d)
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

// Limits on what a reader takes from a folder an agent can write.
const (
	maxMeta     = 64 << 10
	MaxReadSize = 8 << 20 // of one transcript; more is cut with a note
	maxEntries  = 200000  // directory entries looked at
)

// openDir opens the transcripts folder of an agent for reading. A missing
// folder is not an error to callers that list (nil, nil); a linked or
// unreadable one is refused.
func openDir(agentDir string) (*safefs.Dir, error) {
	d, err := safefs.Open(agentDir, DirName)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return d, err
}

func readMeta(d *safefs.Dir, id string) (Meta, bool) {
	b, cut, err := d.ReadFile(id+".meta.json", maxMeta)
	if err != nil || cut {
		return Meta{}, false
	}
	var m Meta
	if json.Unmarshal(b, &m) != nil || m.ID != id || !ValidID(m.ID) {
		return Meta{}, false
	}
	if m.Status == StatusRunning {
		var last time.Time
		for _, n := range []string{id + ".meta.json", id + ".jsonl"} {
			if fi, err := d.Lstat(n); err == nil && fi.ModTime().After(last) {
				last = fi.ModTime()
			}
		}
		if !last.IsZero() && time.Since(last) > StaleAfter {
			m.Status, m.End = StatusInterrupted, last.UTC()
		}
	}
	return m, true
}

func ids(d *safefs.Dir) []string {
	names, _, err := d.Names(maxEntries)
	if err != nil && len(names) == 0 {
		return nil
	}
	var out []string
	for _, n := range names {
		if id, ok := strings.CutSuffix(n, ".meta.json"); ok && ValidID(id) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func readAllMeta(d *safefs.Dir) []Meta {
	var out []Meta
	for _, id := range ids(d) {
		if m, ok := readMeta(d, id); ok {
			out = append(out, m)
		}
	}
	return out
}

// List returns the newest runs first (all if limit <= 0). A missing or refused
// folder lists nothing.
func List(agentDir string, limit int) []Meta {
	d, err := openDir(agentDir)
	if d == nil || err != nil {
		return nil
	}
	defer d.Close()
	all := ids(d)
	var out []Meta
	for i := len(all) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		if m, ok := readMeta(d, all[i]); ok {
			out = append(out, m)
		}
	}
	return out
}

// Count is the number of runs on disk.
func Count(agentDir string) int {
	d, err := openDir(agentDir)
	if d == nil || err != nil {
		return 0
	}
	defer d.Close()
	return len(ids(d))
}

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
	d, err := openDir(agentDir)
	if err != nil {
		return "", err
	}
	if d == nil {
		return "", fmt.Errorf("%w: %s", ErrNoRun, ref)
	}
	defer d.Close()
	if _, ok := readMeta(d, ref); !ok {
		return "", fmt.Errorf("%w: %s", ErrNoRun, ref)
	}
	return ref, nil
}

// Neighbour is the id of the run before (dir < 0) or after (dir > 0) id, "" if none.
func Neighbour(agentDir, id string, dir int) string {
	d, err := openDir(agentDir)
	if d == nil || err != nil {
		return ""
	}
	defer d.Close()
	all := ids(d)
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
// (the writer crashed) is ignored. At most MaxReadSize bytes are read; a longer
// transcript ends with a "cut" note event.
func Read(agentDir, id string) (Meta, []Event, error) {
	if !ValidID(id) {
		return Meta{}, nil, fmt.Errorf("%q is not a run id", id)
	}
	d, err := openDir(agentDir)
	if err != nil {
		return Meta{}, nil, err
	}
	if d == nil {
		return Meta{}, nil, fmt.Errorf("%w: %s", ErrNoRun, id)
	}
	defer d.Close()
	m, ok := readMeta(d, id)
	if !ok {
		return Meta{}, nil, fmt.Errorf("%w: %s", ErrNoRun, id)
	}
	b, cut, err := d.ReadFile(id+".jsonl", MaxReadSize)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, safefs.ErrNotRegular) {
			return m, nil, nil // skipped runs have no events; anything odd shows nothing
		}
		return m, nil, nil
	}
	lines := bytes.Split(b, []byte("\n"))
	if cut && len(lines) > 0 {
		lines = lines[:len(lines)-1] // the last line may be partial
	}
	var evs []Event
	for _, line := range lines {
		if len(line) == 0 || len(line) > maxLine {
			continue
		}
		var e Event
		if json.Unmarshal(line, &e) == nil && e.Type != "" {
			evs = append(evs, e)
		}
	}
	if cut {
		evs = append(evs, Event{Type: EvNote, Text: fmt.Sprintf("[... cut: this transcript is larger than %d MB; the rest is in the file]", MaxReadSize>>20), Cut: true})
	}
	return m, evs, nil
}

// Delete removes one run (its events and index entry).
func Delete(agentDir, id string) error {
	if !ValidID(id) {
		return fmt.Errorf("%q is not a run id", id)
	}
	d, err := openDir(agentDir)
	if err != nil {
		return err
	}
	if d == nil {
		return fmt.Errorf("%w: %s", ErrNoRun, id)
	}
	defer d.Close()
	return deleteIn(d, id)
}

func deleteIn(d *safefs.Dir, id string) error {
	if _, ok := readMeta(d, id); !ok {
		return fmt.Errorf("%w: %s", ErrNoRun, id)
	}
	_ = d.Remove(id + ".jsonl")
	return d.Remove(id + ".meta.json")
}

// DeleteAll removes every run and returns how many.
func DeleteAll(agentDir string) (int, error) {
	d, err := openDir(agentDir)
	if d == nil || err != nil {
		return 0, err
	}
	defer d.Close()
	n := 0
	for _, id := range ids(d) {
		if err := deleteIn(d, id); err == nil {
			n++
		} else if !errors.Is(err, ErrNoRun) {
			return n, err
		}
	}
	return n, nil
}

// LastReply is the final reply of the newest completed run of kind schedule,
// for the next fresh run to see ("" if none). It comes from files the agent
// can write, so it is data to be marked as such, never trusted.
func LastReply(agentDir string) (text string, m Meta) {
	d, err := openDir(agentDir)
	if d == nil || err != nil {
		return "", Meta{}
	}
	all := ids(d)
	d.Close()
	for i := len(all) - 1; i >= 0 && i >= len(all)-20; i-- {
		mm, evs, err := Read(agentDir, all[i])
		if err != nil {
			continue
		}
		if mm.Kind != KindSchedule || mm.Status != StatusCompleted {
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

// IDTime is the time an id was made at (ok false if it does not parse).
func IDTime(id string) (time.Time, bool) {
	if !ValidID(id) {
		return time.Time{}, false
	}
	t, err := time.Parse("20060102T150405Z", id[:16])
	return t, err == nil
}

// ---------- a cached view of the run list ----------
//
// Lists that refresh often (the agents list every 3 seconds, the host's alert
// pass every 10) must not read the folder of every agent each time: with
// thousands of runs that is tens of milliseconds per agent. The listing is
// cached by the folder's modification time, and finished runs (which never
// change) are read once. A run that is still running is read again each time.

type cacheEnt struct {
	mod      time.Time // the folder's modification time when it was listed
	listedAt time.Time
	ids      []string
	metas    map[string]Meta
}

var (
	cacheMu     sync.Mutex
	cacheMap    = map[string]*cacheEnt{}
	cacheNow    = time.Now         // a variable for tests
	cacheMaxAge = 30 * time.Second // a listing is never trusted longer than this, whatever the mtime says
	cacheQuiet  = 2 * time.Second  // a listing taken this soon after the folder changed is not trusted at all
	cacheList   atomic.Int64       // folder listings made (tests count them)
	cacheRead   atomic.Int64       // meta files read
)

// maxCached bounds the metas one folder keeps in memory.
const maxCached = 400

// cached returns the sorted ids of the agent's runs and a reader for their
// metas, listing the folder only when it changed.
func cachedIDs(agentDir string) ([]string, *cacheEnt, *safefs.Dir) {
	d, err := openDir(agentDir)
	if d == nil || err != nil {
		return nil, nil, nil
	}
	fi, err := d.Lstat(".")
	cacheMu.Lock()
	defer cacheMu.Unlock()
	now := cacheNow()
	e := cacheMap[agentDir]
	// The folder's mtime is not proof that nothing changed: a process can set it
	// back, and a coarse or lazy file system reports old values. So a listing is
	// reused only when the mtime is the same, the listing was taken well after
	// that mtime (a change in the same clock tick would not show), and it is
	// not older than cacheMaxAge.
	if err == nil && e != nil && e.mod.Equal(fi.ModTime()) && e.listedAt.Sub(e.mod) >= cacheQuiet && now.Sub(e.listedAt) < cacheMaxAge && !now.Before(e.listedAt) {
		return e.ids, e, d
	}
	cacheList.Add(1)
	if e == nil {
		e = &cacheEnt{metas: map[string]Meta{}}
		if len(cacheMap) > 256 {
			cacheMap = map[string]*cacheEnt{}
		}
		cacheMap[agentDir] = e
	}
	e.ids = ids(d)
	e.listedAt = now
	if err == nil {
		e.mod = fi.ModTime()
	}
	return e.ids, e, d
}

func (e *cacheEnt) meta(d *safefs.Dir, id string) (Meta, bool) {
	cacheMu.Lock()
	m, ok := e.metas[id]
	cacheMu.Unlock()
	if ok && m.Status != StatusRunning && m.Status != StatusInterrupted { // those can still change (a slow run that finishes)
		return m, true
	}
	cacheRead.Add(1)
	m, ok = readMeta(d, id)
	if ok {
		cacheMu.Lock()
		if len(e.metas) >= maxCached {
			e.metas = map[string]Meta{}
		}
		e.metas[id] = m
		cacheMu.Unlock()
	}
	return m, ok
}

// Recent is List through the cache: the newest limit runs, newest first.
func Recent(agentDir string, limit int) []Meta {
	all, e, d := cachedIDs(agentDir)
	if d == nil {
		return nil
	}
	defer d.Close()
	if limit > maxCached {
		limit = maxCached
	}
	var out []Meta
	for i := len(all) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		if m, ok := e.meta(d, all[i]); ok {
			out = append(out, m)
		}
	}
	return out
}

// IDsFresh is IDs read from the folder, never from the cache (the alert pass
// uses it: it must not be blinded by a folder time).
func IDsFresh(agentDir string) []string {
	d, err := openDir(agentDir)
	if d == nil || err != nil {
		return nil
	}
	defer d.Close()
	return ids(d)
}

// IDs are the ids of the runs on disk, oldest first (through the cache).
func IDs(agentDir string) []string {
	all, _, d := cachedIDs(agentDir)
	if d == nil {
		return nil
	}
	d.Close()
	return append([]string(nil), all...)
}

// ReadMeta is one run's meta (ok false if it is missing or unreadable).
func ReadMeta(agentDir, id string) (Meta, bool) {
	if !ValidID(id) {
		return Meta{}, false
	}
	d, err := openDir(agentDir)
	if d == nil || err != nil {
		return Meta{}, false
	}
	defer d.Close()
	return readMeta(d, id)
}

// CacheStats says how many folder listings and meta reads the cached readers
// have made so far (tests use it to show that an unchanged folder costs none).
func CacheStats() (listings, metaReads int64) { return cacheList.Load(), cacheRead.Load() }
