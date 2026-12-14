package control

import (
	"errors"
	"strings"
	"time"
	"unicode"
)

// StreamTTL is how long an in-progress reply may go without an update before
// the server drops it.
var StreamTTL = 2 * time.Minute

// WakeEvery is the least time between two wake-ups of the pollers of one
// agent caused by deltas: a flood of deltas is applied (the text is bounded)
// but readers hear of it about 10 times a second at most.
var WakeEvery = 100 * time.Millisecond

// endedKeep is how many ended stream ids are remembered per agent.
const endedKeep = 8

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
	// lastWake and wakeTimer coalesce the wake-ups; expiry is the timer that
	// drops the stream when it goes quiet.
	pubSeq    int // what readers see: updated only when they are woken
	pubText   string
	lastWake  time.Time
	wakeTimer *time.Timer
	expiry    *time.Timer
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
	for _, e := range c.ended[agent] {
		if e == id {
			return nil
		}
	}
	if c.streams == nil {
		c.streams = map[string]*stream{}
	}
	s := c.streams[agent]
	if s == nil || s.id != id {
		if s != nil {
			s.stop()
		}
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
	c.armExpiry(agent, s)
	if d := WakeEvery - now.Sub(s.lastWake); d <= 0 {
		if s.wakeTimer != nil { // this wake serves it: do not wake twice
			s.wakeTimer.Stop()
			s.wakeTimer = nil
		}
		s.publish(now)
		c.wake(agent)
	} else if s.wakeTimer == nil {
		s.wakeTimer = time.AfterFunc(d, func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.streams[agent] == s && s.wakeTimer != nil {
				s.wakeTimer = nil
				if c.now().Sub(s.lastWake) >= WakeEvery { // else a delta already woke them
					s.publish(c.now())
					c.wake(agent)
				}
			}
		})
	}
	return nil
}

// publish makes the current text what live readers see.
func (s *stream) publish(now time.Time) {
	s.pubSeq, s.pubText, s.lastWake = s.seq, s.text, now
}

func (s *stream) stop() {
	if s.wakeTimer != nil {
		s.wakeTimer.Stop()
		s.wakeTimer = nil
	}
	if s.expiry != nil {
		s.expiry.Stop()
		s.expiry = nil
	}
}

// armExpiry (re)starts the timer that drops a stream with no update for
// StreamTTL and wakes its pollers, so no sweep runs on the delta path.
// c.mu must be held.
func (c *Chat) armExpiry(agent string, s *stream) {
	if s.expiry != nil {
		s.expiry.Reset(StreamTTL)
		return
	}
	s.expiry = time.AfterFunc(StreamTTL, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.streams[agent] != s {
			return
		}
		if left := StreamTTL - c.now().Sub(s.updated); left > 0 {
			s.expiry.Reset(left)
			return
		}
		s.stop()
		delete(c.streams, agent)
		c.wake(agent)
	})
}

func utf8RuneStart(s string) bool { return s == "" || (s[0]&0xC0) != 0x80 }

// markEnded remembers a finished stream id (the last endedKeep per agent).
func (c *Chat) markEnded(agent, id string) {
	if c.ended == nil {
		c.ended = map[string][]string{}
	}
	l := c.ended[agent]
	for _, e := range l {
		if e == id {
			return
		}
	}
	l = append(l, id)
	if len(l) > endedKeep {
		l = l[len(l)-endedKeep:]
	}
	c.ended[agent] = l
}

// endStream drops the agent's stream (its final message arrived) and
// remembers the id so a late delta is ignored. c.mu must be held.
func (c *Chat) endStream(agent, id string) {
	s := c.streams[agent]
	if s != nil {
		s.stop()
		c.markEnded(agent, s.id)
		delete(c.streams, agent)
	}
	if id != "" {
		c.markEnded(agent, id)
	}
}

// Stream returns the agent's in-progress reply, or nil.
func (c *Chat) Stream(agent string) *StreamInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.streamLocked(agent)
}

// streamLocked is the stream as it is now; liveLocked is what live pollers
// see, which changes at most once per WakeEvery (a poll compares it with its
// cursor, so a view that changed on every delta would make a flood return
// every poll at once).
func (c *Chat) liveLocked(agent string) *StreamInfo {
	if c.streamLocked(agent) == nil {
		return nil
	}
	s := c.streams[agent]
	if s.pubText == "" {
		return nil
	}
	return &StreamInfo{ID: s.id, Seq: s.pubSeq, Text: s.pubText}
}

func (c *Chat) streamLocked(agent string) *StreamInfo {
	s := c.streams[agent]
	if s != nil && c.now().Sub(s.updated) > StreamTTL { // the timer is only a wake-up
		s.stop()
		delete(c.streams, agent)
		s = nil
	}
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
