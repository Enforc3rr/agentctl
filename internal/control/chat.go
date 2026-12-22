package control

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Chat limits.
const (
	// MaxText is the longest chat message, in bytes.
	MaxText = 16 << 10
	// MaxWait is the longest a long-poll request may be held.
	MaxWait = 30 * time.Second
)

// Message senders.
const (
	FromOperator = "operator"
	FromAgent    = "agent"
)

// OperatorTokenFile is the per-machine file (in .agentctl) that holds the
// operator token while `agentctl serve` runs.
const OperatorTokenFile = "operator-token"

// ErrTooLong and ErrEmpty are returned for messages outside the limits.
var (
	ErrTooLong = fmt.Errorf("message too long (max %d KiB)", MaxText>>10)
	ErrEmpty   = errors.New("message is empty")
)

var idRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Message is one chat message. IDs grow by one per message in a conversation.
type Message struct {
	ID   string    `json:"id"`
	Time time.Time `json:"time"`
	From string    `json:"from"`
	Text string    `json:"text"`
	// Kind is empty for ordinary messages and KindAlert for one that agentctl
	// itself posted about a scheduled run (its text also starts "[alert]", so a
	// reader that does not know the field still shows the mark).
	Kind string `json:"kind,omitempty"`
}

// KindAlert marks a message posted by agentctl's alerts.
const KindAlert = "alert"

// LabelAgentAlertText keeps an agent from passing its own words off as an
// alert: text that starts like one gets a label in front. (Readers show a
// message by its Kind, which only agentctl can set; this keeps the text honest
// for those that show only the text.)
func LabelAgentAlertText(text string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(text)), "[alert]") {
		return "(the agent's own words) " + text
	}
	return text
}

// CleanText removes control characters except newline and tab (and invalid
// UTF-8) and trims surrounding whitespace.
func CleanText(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || spoofing(r) {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// spoofing reports invisible characters that can reorder or hide text in a
// terminal: bidi overrides and isolates, zero-width spaces and the BOM. (The
// zero-width joiners stay: emoji sequences need them.)
func spoofing(r rune) bool {
	return r == 0x200B || r == 0x200E || r == 0x200F || (r >= 0x202A && r <= 0x202E) ||
		(r >= 0x2060 && r <= 0x2064) || (r >= 0x2066 && r <= 0x2069) || r == 0xFEFF
}

// Conversation file limits. A file past maxFile is rotated: the old one is
// kept as <id>.1.jsonl and the new one starts with the last messages, so a
// conversation stays readable and no file grows without bound.
const (
	maxFile      = 1 << 20
	keepMessages = 200
	keepBytes    = 256 << 10
)

// Chat stores conversations, one append-only JSON-lines file per agent, and
// wakes waiting readers when a message arrives. Only `agentctl serve` writes;
// it keeps the parsed messages of each file in memory, so a poll never reads
// the disk.
type Chat struct {
	Dir string
	Now func() time.Time // nil means time.Now
	// Lock, if set, is a cross-process lock taken around changes to the
	// files, so `agentctl agent delete` (which removes a conversation from
	// another process) does not race with serve.
	Lock func() (func(), error)

	mu      sync.Mutex
	convs   map[string]*conv
	waiters map[string]chan struct{} // closed (and replaced) on every append or delta
	streams map[string]*stream       // in-progress replies, memory only
	ended   map[string][]string      // the last few stream ids that ended, per agent
}

// conv is the in-memory state of one conversation.
type conv struct {
	msgs []Message // the messages in the current file
	last int       // highest id assigned
	mark int       // highest id delivered to the agent by recv
	size int64     // bytes in the current file
}

func (c *Chat) path(agent string) (string, error) {
	if !idRe.MatchString(agent) {
		return "", fmt.Errorf("invalid agent id %q", agent)
	}
	return filepath.Join(c.Dir, agent+".jsonl"), nil
}

func markPath(p string) string { return strings.TrimSuffix(p, ".jsonl") + ".mark" }

func (c *Chat) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func (c *Chat) lock() (func(), error) {
	if c.Lock == nil {
		return func() {}, nil
	}
	return c.Lock()
}

func (c *Chat) prepareDir() error {
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(c.Dir, 0o700) // MkdirAll leaves an existing folder as it was
}

// load returns the conversation, reading its file the first time. A last line
// without a newline is a torn write from a crash: the file is cut back to the
// last newline so the next message does not glue onto it. The ids come from
// valid lines only. c.mu must be held.
func (c *Chat) load(agent, p string) (*conv, error) {
	if cv := c.convs[agent]; cv != nil {
		return cv, nil
	}
	cv := &conv{}
	data, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if n := len(data); n > 0 && data[n-1] != '\n' {
		end := bytesLastIndex(data, '\n') + 1
		if err := os.Truncate(p, int64(end)); err != nil {
			return nil, err
		}
		data = data[:end]
	}
	cv.size = int64(len(data))
	for _, line := range strings.Split(string(data), "\n") {
		var m Message
		if json.Unmarshal([]byte(line), &m) != nil {
			continue
		}
		if n, err := strconv.Atoi(m.ID); err == nil && n > cv.last {
			cv.msgs = append(cv.msgs, m)
			cv.last = n
		}
	}
	if b, err := os.ReadFile(markPath(p)); err == nil {
		cv.mark, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	if c.convs == nil {
		c.convs = map[string]*conv{}
	}
	c.convs[agent] = cv
	return cv, nil
}

func bytesLastIndex(b []byte, x byte) int {
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] == x {
			return i
		}
	}
	return -1
}

// Append stores a message and wakes anyone waiting on the conversation. The
// text is cleaned first; an empty or over-long text is refused.
func (c *Chat) Append(agent, from, text string) (Message, error) {
	return c.AppendStream(agent, from, text, "")
}

// AppendStream is Append for the final message of a stream: it ends the
// agent's in-progress reply (an agent message always does, whatever its id).
func (c *Chat) AppendStream(agent, from, text, streamID string) (Message, error) {
	return c.appendKind(agent, from, text, streamID, "")
}

// AppendAlert stores a message from agentctl's alerts: it appears as the agent's
// own, marked as an alert, and does not end a reply in progress.
func (c *Chat) AppendAlert(agent, text string) (Message, error) {
	return c.appendKind(agent, FromAgent, text, "", KindAlert)
}

func (c *Chat) appendKind(agent, from, text, streamID, kind string) (Message, error) {
	if from != FromOperator && from != FromAgent {
		return Message{}, errors.New("bad sender")
	}
	if len(text) > 2*MaxText { // do not even clean something absurd
		return Message{}, ErrTooLong
	}
	text = CleanText(text)
	if kind == "" && from == FromAgent {
		text = LabelAgentAlertText(text)
	}
	if text == "" {
		return Message{}, ErrEmpty
	}
	if len(text) > MaxText {
		return Message{}, ErrTooLong
	}
	p, err := c.path(agent)
	if err != nil {
		return Message{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	unlock, err := c.lock()
	if err != nil {
		return Message{}, err
	}
	defer unlock()
	if err := c.prepareDir(); err != nil {
		return Message{}, err
	}
	cv, err := c.load(agent, p)
	if err != nil {
		return Message{}, err
	}
	if cv.size > maxFile {
		if err := c.rotate(p, cv); err != nil {
			return Message{}, err
		}
	}
	m := Message{ID: strconv.Itoa(cv.last + 1), Time: c.now(), From: from, Text: text, Kind: kind}
	line, err := marshalLine(m)
	if err != nil {
		return Message{}, err
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return Message{}, err
	}
	_, werr := f.Write(line)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return Message{}, werr
	}
	cv.last++
	cv.size += int64(len(line))
	cv.msgs = append(cv.msgs, m)
	if from == FromAgent && kind == "" {
		c.endStream(agent, streamID)
	}
	c.wake(agent)
	return m, nil
}

func marshalLine(m Message) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m); err != nil {
		return nil, err
	}
	return b.Bytes(), nil // Encode ends the line with a newline
}

// rotate moves the full file to <id>.1.jsonl and starts a new one with the
// last messages, so ids continue and recent history stays readable.
func (c *Chat) rotate(p string, cv *conv) error {
	keep, size := cv.msgs, 0
	var lines [][]byte
	for i := len(cv.msgs) - 1; i >= 0 && len(lines) < keepMessages; i-- {
		l, err := marshalLine(cv.msgs[i])
		if err != nil {
			return err
		}
		if size+len(l) > keepBytes {
			break
		}
		size += len(l)
		lines = append(lines, l)
		keep = cv.msgs[i:]
	}
	var out []byte
	for i := len(lines) - 1; i >= 0; i-- {
		out = append(out, lines[i]...)
	}
	if err := os.Rename(p, strings.TrimSuffix(p, ".jsonl")+".1.jsonl"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := WriteFileAtomic(p, out, 0o600); err != nil {
		return err
	}
	cv.msgs, cv.size = append([]Message(nil), keep...), int64(len(out))
	return nil
}

// Poll reads messages with an id greater than after, optionally only from one
// sender (from == "" means both). If there are none and wait > 0 it holds up
// to wait for a new one, and returns an empty list on timeout (ctx.Err() if
// ctx ends). If after is newer than anything stored (the conversation was
// replaced) it returns everything stored with reset true, so the caller can
// restart its cursor instead of asking again.
//
// With recv set the caller is the agent: an empty after resumes from the
// delivery mark, and what is returned (or acknowledged by after) moves the
// mark up, so the agent needs no cursor of its own.
func (c *Chat) Poll(ctx context.Context, agent, after, from string, wait time.Duration, recv bool) (msgs []Message, reset bool, err error) {
	msgs, reset, _, err = c.PollLive(ctx, agent, after, from, wait, recv, nil)
	return
}

// LiveCursor is what a streaming reader has already seen of the agent's
// in-progress reply (the zero value: nothing). A poll given one also wakes
// when that changes.
type LiveCursor struct {
	ID  string
	Seq int
}

func (l LiveCursor) differs(s *StreamInfo) bool {
	if s == nil {
		return l.ID != ""
	}
	return s.ID != l.ID || s.Seq != l.Seq
}

// PollLive is Poll for a reader that also wants the reply in progress: with
// live set it returns as soon as the stream differs from live (a delta
// arrived, or the stream ended), and returns the stream as it is now.
func (c *Chat) PollLive(ctx context.Context, agent, after, from string, wait time.Duration, recv bool, live *LiveCursor) (msgs []Message, reset bool, st *StreamInfo, err error) {
	p, err := c.path(agent)
	if err != nil {
		return nil, false, nil, err
	}
	var timer <-chan time.Time
	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		timer = t.C
	}
	for {
		c.mu.Lock()
		cv, err := c.load(agent, p)
		if err != nil {
			c.mu.Unlock()
			return nil, false, nil, err
		}
		cut := 0
		if after != "" {
			cut, _ = strconv.Atoi(after)
		} else if recv {
			cut = cv.mark
		}
		if cut > cv.last {
			cut, reset = 0, true
		}
		out := []Message{}
		for _, m := range cv.msgs {
			if n, _ := strconv.Atoi(m.ID); n > cut && (from == "" || m.From == from) {
				out = append(out, m)
			}
		}
		st = nil
		changed := false
		if live != nil {
			st = c.liveLocked(agent)
			changed = live.differs(st)
		}
		if len(out) > 0 || reset || changed || timer == nil {
			if recv {
				to := cv.mark
				if reset {
					to = min(to, cv.last)
				} else if after != "" {
					to = max(to, cut)
				}
				if len(out) > 0 {
					to, _ = strconv.Atoi(out[len(out)-1].ID)
				}
				if err := c.setMark(p, cv, to); err != nil {
					c.mu.Unlock()
					return nil, false, nil, errors.New("could not record delivery")
				}
			}
			c.mu.Unlock()
			return out, reset, st, nil
		}
		// Take the wake-up channel under the same lock as the read, so a
		// message that lands in between is not missed.
		if c.waiters == nil {
			c.waiters = map[string]chan struct{}{}
		}
		ch := c.waiters[agent]
		if ch == nil {
			ch = make(chan struct{})
			c.waiters[agent] = ch
		}
		c.mu.Unlock()
		select {
		case <-ch:
		case <-timer:
			if live != nil {
				c.mu.Lock()
				st = c.liveLocked(agent)
				c.mu.Unlock()
			}
			return []Message{}, false, st, nil
		case <-ctx.Done():
			return nil, false, nil, ctx.Err()
		}
	}
}

// setMark records how far the agent has been served. c.mu is held.
func (c *Chat) setMark(p string, cv *conv, to int) error {
	if to == cv.mark {
		return nil
	}
	if err := c.prepareDir(); err != nil {
		return err
	}
	if err := WriteFileAtomic(markPath(p), []byte(strconv.Itoa(to)+"\n"), 0o600); err != nil {
		return err
	}
	cv.mark = to
	return nil
}

// After is Poll without waiting, for readers that only want the messages.
func (c *Chat) After(agent, after, from string) ([]Message, error) {
	m, _, err := c.Poll(context.Background(), agent, after, from, 0, false)
	return m, err
}

// Remove deletes an agent's conversation files.
func (c *Chat) Remove(agent string) error {
	p, err := c.path(agent)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	unlock, err := c.lock()
	if err != nil {
		return err
	}
	defer unlock()
	delete(c.convs, agent)
	if st := c.streams[agent]; st != nil {
		st.stop()
	}
	delete(c.streams, agent)
	delete(c.ended, agent)
	for _, f := range []string{p, markPath(p), strings.TrimSuffix(p, ".jsonl") + ".1.jsonl"} {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// NewOperatorToken makes a random token and writes it to path (mode 0600).
func NewOperatorToken(path string) (string, error) {
	tok, err := NewToken()
	if err != nil {
		return "", err
	}
	if err := WriteFileAtomic(path, []byte(tok+"\n"), 0o600); err != nil {
		return "", err
	}
	return tok, nil
}

// parseWait reads a request's wait: empty is 0, the maximum is 30s.
func parseWait(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, errors.New("bad wait")
	}
	if d > MaxWait {
		d = MaxWait
	}
	return d, nil
}

// EnableChat adds the chat requests to the server. operatorHash is the
// HashToken of the operator token. resolve turns the operator's agent name or
// id into an agent id (nil: the value is taken as an id).
func (s *Server) EnableChat(c *Chat, operatorHash string, resolve func(ref string) (string, error)) {
	s.chat = c
	s.opHash = operatorHash
	// Agent side: an agent only ever sees its own conversation, because the
	// agent id comes from its token and never from the request.
	s.Handlers["send"] = func(id string, r *Request) Response {
		m, err := c.AppendStream(id, FromAgent, r.Text, r.Stream)
		if err != nil {
			return Response{Error: err.Error()}
		}
		return Response{OK: true, ID: m.ID}
	}
	// chat.delta: partial text of a reply in progress (memory only).
	s.Handlers["chat.delta"] = func(id string, r *Request) Response {
		if err := c.Delta(id, r.Stream, r.Text, r.Reset); err != nil {
			return Response{Error: err.Error()}
		}
		return Response{OK: true}
	}
	s.Handlers["recv"] = func(id string, r *Request) Response {
		return pollResponse(r, c, id, FromOperator, true)
	}
	res := func(r *Request) (string, error) {
		if r.Agent == "" {
			return "", errors.New("agent is required")
		}
		if resolve == nil {
			return r.Agent, nil
		}
		return resolve(r.Agent)
	}
	s.OpHandlers["chat.send"] = func(r *Request) Response {
		id, err := res(r)
		if err != nil {
			return Response{Error: err.Error()}
		}
		m, err := c.Append(id, FromOperator, r.Text)
		if err != nil {
			return Response{Error: err.Error()}
		}
		return Response{OK: true, ID: m.ID}
	}
	// chat.alert: agentctl's own alert about a scheduled run, posted by the
	// host process of the agent (never by the agent).
	s.OpHandlers["chat.alert"] = func(r *Request) Response {
		id, err := res(r)
		if err != nil {
			return Response{Error: err.Error()}
		}
		m, err := c.AppendAlert(id, r.Text)
		if err != nil {
			return Response{Error: err.Error()}
		}
		return Response{OK: true, ID: m.ID}
	}
	s.OpHandlers["chat.history"] = func(r *Request) Response {
		id, err := res(r)
		if err != nil {
			return Response{Error: err.Error()}
		}
		return pollResponse(r, c, id, "", false)
	}
}

func pollResponse(r *Request, c *Chat, agent, from string, recv bool) Response {
	wait, err := parseWait(r.Wait)
	if err != nil {
		return Response{Error: err.Error()}
	}
	ctx := r.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	var live *LiveCursor
	if r.Live {
		live = &LiveCursor{ID: r.Stream, Seq: r.Seq}
	}
	msgs, reset, st, err := c.PollLive(ctx, agent, r.After, from, wait, recv, live)
	if err != nil {
		if ctx.Err() != nil {
			return Response{Error: "cancelled"}
		}
		return Response{Error: err.Error()}
	}
	return Response{OK: true, Messages: &msgs, Reset: reset, Stream: st}
}

// operatorOK compares a presented operator token with the stored hash.
func (s *Server) operatorOK(tok string) bool {
	if tok == "" || s.opHash == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(HashToken(tok)), []byte(s.opHash)) == 1
}
