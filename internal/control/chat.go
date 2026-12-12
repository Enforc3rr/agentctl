package control

import (
	"bufio"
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
	// maxPolls caps requests held open at once (they also count against maxConns).
	maxPolls = 16
	// maxChatLine bounds one stored line when reading a conversation back.
	maxChatLine = 256 << 10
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
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// Chat stores conversations, one append-only JSON-lines file per agent, and
// wakes waiting readers when a message arrives. Only the server writes.
type Chat struct {
	Dir string
	Now func() time.Time // nil means time.Now

	mu      sync.Mutex
	last    map[string]int           // agent id -> last message number
	waiters map[string]chan struct{} // closed (and replaced) on every append
}

func (c *Chat) path(agent string) (string, error) {
	if !idRe.MatchString(agent) {
		return "", fmt.Errorf("invalid agent id %q", agent)
	}
	return filepath.Join(c.Dir, agent+".jsonl"), nil
}

func (c *Chat) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

// Append stores a message and wakes anyone waiting on the conversation. The
// text is cleaned first; an empty or over-long text is refused.
func (c *Chat) Append(agent, from, text string) (Message, error) {
	if from != FromOperator && from != FromAgent {
		return Message{}, errors.New("bad sender")
	}
	if len(text) > 2*MaxText { // do not even clean something absurd
		return Message{}, ErrTooLong
	}
	text = CleanText(text)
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
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return Message{}, err
	}
	n, ok := c.last[agent]
	if !ok {
		msgs, err := readMessages(p)
		if err != nil {
			return Message{}, err
		}
		if len(msgs) > 0 {
			n, _ = strconv.Atoi(msgs[len(msgs)-1].ID)
		}
	}
	m := Message{ID: strconv.Itoa(n + 1), Time: c.now(), From: from, Text: text}
	line, err := json.Marshal(m)
	if err != nil {
		return Message{}, err
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return Message{}, err
	}
	_, werr := f.Write(append(line, '\n'))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return Message{}, werr
	}
	if c.last == nil {
		c.last = map[string]int{}
	}
	c.last[agent] = n + 1
	if ch := c.waiters[agent]; ch != nil {
		close(ch)
		delete(c.waiters, agent)
	}
	return m, nil
}

// readMessages reads a conversation file; a missing file is empty and a
// damaged line (a torn write) is skipped.
func readMessages(path string) ([]Message, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var out []Message
	br := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := readLine(br, maxChatLine)
		if err != nil {
			if errors.Is(err, errTooLong) {
				return out, fmt.Errorf("%s: line too long", path)
			}
			return out, nil // EOF: a last line without newline is a torn write
		}
		var m Message
		if json.Unmarshal(line, &m) == nil && m.ID != "" {
			out = append(out, m)
		}
	}
}

// After returns the messages with an id greater than after, optionally only
// those from one sender (from == "" means both). An after id that is newer
// than anything stored (the file was replaced) is treated as empty.
func (c *Chat) After(agent, after, from string) ([]Message, error) {
	p, err := c.path(agent)
	if err != nil {
		return nil, err
	}
	msgs, err := readMessages(p)
	if err != nil {
		return nil, err
	}
	cut := 0
	if after != "" {
		cut, _ = strconv.Atoi(after)
		if len(msgs) > 0 {
			if last, _ := strconv.Atoi(msgs[len(msgs)-1].ID); cut > last {
				cut = 0
			}
		}
	}
	out := []Message{}
	for _, m := range msgs {
		if n, _ := strconv.Atoi(m.ID); n > cut && (from == "" || m.From == from) {
			out = append(out, m)
		}
	}
	return out, nil
}

// Wait is After, but when nothing is new it holds for up to wait for a new
// message. It returns an empty list on timeout and ctx.Err() if ctx ends.
func (c *Chat) Wait(ctx context.Context, agent, after, from string, wait time.Duration) ([]Message, error) {
	var timer <-chan time.Time
	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		timer = t.C
	}
	for {
		// Take the wake-up channel before reading, so a message that lands
		// in between is not missed.
		c.mu.Lock()
		if c.waiters == nil {
			c.waiters = map[string]chan struct{}{}
		}
		ch := c.waiters[agent]
		if ch == nil {
			ch = make(chan struct{})
			c.waiters[agent] = ch
		}
		c.mu.Unlock()
		msgs, err := c.After(agent, after, from)
		if err != nil || len(msgs) > 0 || timer == nil {
			return msgs, err
		}
		select {
		case <-ch:
		case <-timer:
			return []Message{}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Remove deletes an agent's conversation.
func (c *Chat) Remove(agent string) error {
	p, err := c.path(agent)
	if err != nil {
		return err
	}
	c.mu.Lock()
	delete(c.last, agent)
	c.mu.Unlock()
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// NewOperatorToken makes a random token and writes it to path (mode 0600).
func NewOperatorToken(path string) (string, error) {
	tok, err := NewToken()
	if err != nil {
		return "", err
	}
	if err := atomicWrite(path, []byte(tok+"\n"), 0o600); err != nil {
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
		m, err := c.Append(id, FromAgent, r.Text)
		if err != nil {
			return Response{Error: err.Error()}
		}
		return Response{OK: true, ID: m.ID}
	}
	s.Handlers["recv"] = func(id string, r *Request) Response {
		return pollResponse(r, c, id, FromOperator)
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
	s.OpHandlers["chat.history"] = func(r *Request) Response {
		id, err := res(r)
		if err != nil {
			return Response{Error: err.Error()}
		}
		return pollResponse(r, c, id, "")
	}
}

func pollResponse(r *Request, c *Chat, agent, from string) Response {
	wait, err := parseWait(r.Wait)
	if err != nil {
		return Response{Error: err.Error()}
	}
	ctx := r.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	msgs, err := c.Wait(ctx, agent, r.After, from, wait)
	if err != nil {
		return Response{Error: "cancelled"}
	}
	return Response{OK: true, Messages: &msgs}
}

// operatorOK compares a presented operator token with the stored hash.
func (s *Server) operatorOK(tok string) bool {
	if tok == "" || s.opHash == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(HashToken(tok)), []byte(s.opHash)) == 1
}
