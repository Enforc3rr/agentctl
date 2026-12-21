package agentrun

import (
	"bufio"
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
)

// StreamDriver is a Driver that can report its reply while it is written.
// The supervisor uses TurnStream when a driver has it; the reply it returns
// is still the final message.
type StreamDriver interface {
	Driver
	TurnStream(ctx context.Context, prompt string, st *Streamer) (string, error)
}

// StreamInterval is the least time between two deltas sent for one reply
// (about 4 a second). Text that arrives faster is gathered and sent together.
const StreamInterval = 250 * time.Millisecond

// Streamer sends a reply in progress to the chat as chat.delta requests,
// throttled to one per StreamInterval, from its own goroutine so a slow or
// absent server never slows the model. Streaming is best effort: when a
// delta cannot be delivered the rest of the turn is not streamed (the final
// message is sent as usual and replaces it).
type Streamer struct {
	id       string
	send     func(id, text string, reset bool) error
	interval time.Duration

	mu      sync.Mutex
	cond    *sync.Cond
	pending string
	reset   bool
	sent    int // bytes handed over since the last reset (the server caps a stream)
	any     bool
	busy    bool
	dead    bool
	closed  bool
	last    time.Time
	timer   *time.Timer
}

// NewStreamer returns a streamer for one reply. send delivers one delta.
func NewStreamer(send func(id, text string, reset bool) error) *Streamer {
	s := &Streamer{id: newUUID(), send: send, interval: StreamInterval}
	s.cond = sync.NewCond(&s.mu)
	return s
}

// ID is the stream id, to send with the final message ("" if nothing was
// streamed, so the final message needs none).
func (s *Streamer) ID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.any {
		return ""
	}
	return s.id
}

// Add appends text to the reply.
func (s *Streamer) Add(text string) {
	if s == nil || text == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dead || s.closed || s.sent >= control.MaxText {
		return
	}
	s.pending += text
	s.sent += len(text)
	s.any = true
	s.kick()
}

// Reset discards what the reply showed so far (the model is starting its
// text over, as after a tool call). It does nothing if nothing was shown.
func (s *Streamer) Reset() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.any || s.dead || s.closed {
		return
	}
	s.pending, s.reset, s.sent = "", true, 0
	s.kick()
}

// kick sends what is pending when the interval allows, or arranges to.
func (s *Streamer) kick() {
	if s.busy || s.timer != nil || (s.pending == "" && !s.reset) {
		return
	}
	if wait := s.interval - time.Since(s.last); wait > 0 {
		s.timer = time.AfterFunc(wait, func() {
			s.mu.Lock()
			s.timer = nil
			if !s.closed {
				s.kick()
			}
			s.mu.Unlock()
		})
		return
	}
	s.busy = true
	text, reset := s.pending, s.reset
	s.pending, s.reset = "", false
	s.last = time.Now()
	go func() {
		err := s.send(s.id, text, reset)
		s.mu.Lock()
		s.busy = false
		if err != nil {
			s.dead = true
		} else if !s.closed {
			s.kick()
		}
		s.cond.Broadcast()
		s.mu.Unlock()
	}()
}

// idle reports that nothing is waiting to be sent (tests).
func (s *Streamer) idle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.busy && s.timer == nil && s.pending == "" && !s.reset
}

// Close stops streaming and waits for a delta in flight, so the final message
// sent next cannot be overtaken by it. Text still waiting is dropped: the
// final message has all of it.
func (s *Streamer) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	for s.busy {
		s.cond.Wait()
	}
}

// readLines calls fn for each line of r. A line longer than max is skipped
// (and not kept in memory), so a child's huge line cannot exhaust it.
func readLines(r io.Reader, max int, fn func(line []byte)) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var buf []byte
	skip := false
	for {
		frag, err := br.ReadSlice('\n')
		if !skip {
			buf = append(buf, frag...)
			if len(buf) > max {
				skip, buf = true, nil
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if len(buf) > 0 && !skip {
			if buf[len(buf)-1] == '\n' {
				buf = buf[:len(buf)-1]
			}
			fn(buf)
		}
		buf, skip = nil, false
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// deltaSender is the Streamer send function of the supervisor: chat.delta
// requests on the agent's control socket.
func (s *Supervisor) deltaSender() func(id, text string, reset bool) error {
	if s.deltaFn != nil {
		return s.deltaFn
	}
	return func(id, text string, reset bool) error {
		return control.Send(s.url(), s.o.Token(), control.Request{Type: "chat.delta", Stream: id, Text: text, Reset: reset}, 3*time.Second)
	}
}
