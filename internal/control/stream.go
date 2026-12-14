package control

import (
	"errors"
	"strings"
	"time"
	"unicode"
)

// StreamTTL is how long an in-progress reply may go without an update before
// the server drops it.
const StreamTTL = 2 * time.Minute

// StreamInfo is the reply an agent is writing right now: the text so far.
// Seq grows with every update, so a long poll can tell whether the caller has
// seen the current state. It is kept in memory only, never in the .jsonl.
type StreamInfo struct {
	ID   string `json:"id"`
	Seq  int    `json:"seq"`
	Text string `json:"text"`
}

// stream is one agent's in-progress reply.
type stream struct {
	id      string
	seq     int
	text    string
	updated time.Time
}

// cleanChunk is CleanText without the trim: a delta may begin or end with
// the space between two words.
func cleanChunk(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || spoofing(r) {
			return -1
		}
		return r
	}, s)
}

// ErrBadStream is returned for a missing or malformed stream id.
var ErrBadStream = errors.New("bad stream id")

// Delta adds text to the agent's in-progress reply (reset first discards what
// was there). The stream lives in memory only: the final message, stored with
// Append, ends it. The text of a stream is capped at MaxText bytes (the rest
// is dropped), a stream not updated for StreamTTL is dropped, and a stream id
// that already ended (its final message was stored) is ignored, so a late
// delta cannot bring a finished reply back. Waiting polls wake.
func (c *Chat) Delta(agent, id, text string, reset bool) error {
	if !idRe.MatchString(agent) {
		return errors.New("invalid agent id")
	}
	if !idRe.MatchString(id) {
		return ErrBadStream
	}
	if len(text) > 2*MaxText {
		text = text[:2*MaxText]
	}
	text = cleanChunk(text)
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.sweep(now)
	if c.ended[agent] == id {
		return nil
	}
	if c.streams == nil {
		c.streams = map[string]*stream{}
	}
	s := c.streams[agent]
	if s == nil || s.id != id {
		s = &stream{id: id}
		c.streams[agent] = s
	}
	if reset {
		s.text = ""
	}
	if room := MaxText - len(s.text); room > 0 {
		if len(text) > room {
			text = text[:room]
			for len(text) > 0 && !utf8RuneStart(text[len(text)-1:]) {
				text = text[:len(text)-1]
			}
			text = strings.ToValidUTF8(text, "")
		}
		s.text += text
	}
	s.seq++
	s.updated = now
	c.wake(agent)
	return nil
}

func utf8RuneStart(s string) bool { return s == "" || (s[0]&0xC0) != 0x80 }

// sweep drops expired streams. c.mu must be held.
func (c *Chat) sweep(now time.Time) {
	for a, s := range c.streams {
		if now.Sub(s.updated) > StreamTTL {
			delete(c.streams, a)
		}
	}
}

// endStream drops the agent's stream (its final message arrived) and
// remembers the id so a late delta is ignored. c.mu must be held.
func (c *Chat) endStream(agent, id string) {
	s := c.streams[agent]
	if s != nil {
		if id == "" {
			id = s.id
		}
		delete(c.streams, agent)
	}
	if id != "" {
		if c.ended == nil {
			c.ended = map[string]string{}
		}
		c.ended[agent] = id
	}
}

// Stream returns the agent's in-progress reply, or nil.
func (c *Chat) Stream(agent string) *StreamInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.streamLocked(agent)
}

func (c *Chat) streamLocked(agent string) *StreamInfo {
	c.sweep(c.now())
	s := c.streams[agent]
	if s == nil || s.text == "" {
		return nil
	}
	return &StreamInfo{ID: s.id, Seq: s.seq, Text: s.text}
}

// wake releases everyone waiting on the agent's conversation. c.mu is held.
func (c *Chat) wake(agent string) {
	if ch := c.waiters[agent]; ch != nil {
		close(ch)
		delete(c.waiters, agent)
	}
}
