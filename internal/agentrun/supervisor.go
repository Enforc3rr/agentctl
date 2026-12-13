package agentrun

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
)

// Options configure a supervisor.
type Options struct {
	URL   string        // control socket URL
	Token func() string // the agent's control token (read each time: it may rotate)
	Dir   string        // the agent's folder (first-run marker)
	// Driver runs the turns.
	Driver Driver
	// Task is the first instruction, handled once, on the first ever run.
	Task string
	Log  *log.Logger
	// Wait is the long-poll time (default 25s, at most control.MaxWait).
	Wait time.Duration
	// Heartbeat is the clock-in interval (default 15s).
	Heartbeat time.Duration
	// TurnTimeout bounds one turn (default 1h).
	TurnTimeout time.Duration
	// MaxBackoff bounds the wait between reconnects (default 30s).
	MaxBackoff time.Duration
}

func (o *Options) defaults() {
	if o.Wait <= 0 || o.Wait > control.MaxWait {
		o.Wait = 25 * time.Second
	}
	if o.Heartbeat <= 0 {
		o.Heartbeat = 15 * time.Second
	}
	if o.TurnTimeout <= 0 {
		o.TurnTimeout = time.Hour
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = 30 * time.Second
	}
	if o.Log == nil {
		o.Log = log.New(io.Discard, "", 0)
	}
}

// Supervisor is the loop of one managed agent.
type Supervisor struct {
	o Options

	mu     sync.Mutex
	state  string // idle or working
	task   string
	failed bool // the control server is currently unreachable
	wake   chan struct{}
}

// NewSupervisor returns a supervisor.
func NewSupervisor(o Options) *Supervisor {
	o.defaults()
	return &Supervisor{o: o, state: control.StateIdle, task: "waiting for messages", wake: make(chan struct{}, 1)}
}

// note logs a change of reachability once, not on every failed call.
func (s *Supervisor) note(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case err != nil && !s.failed:
		s.failed = true
		s.o.Log.Printf("control server not reachable (is `agentctl serve` running?): %v; retrying", err)
	case err == nil && s.failed:
		s.failed = false
		s.o.Log.Printf("control server reachable again")
	}
}

func (s *Supervisor) setState(state, task string) {
	s.mu.Lock()
	s.state, s.task = state, task
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Supervisor) heartbeat(ctx context.Context) error {
	s.mu.Lock()
	state, task := s.state, s.task
	s.mu.Unlock()
	err := control.Send(s.o.URL, s.o.Token(), control.Request{Type: "heartbeat", State: state, Task: task}, 5*time.Second)
	if ctx.Err() != nil {
		return nil
	}
	if errors.Is(err, control.ErrUnauthorized) {
		return err
	}
	s.note(err)
	return nil
}

// heartbeats clocks in at every interval and whenever the state changes. A
// wrong token ends the supervisor (cancel) since nothing can work without it.
func (s *Supervisor) heartbeats(ctx context.Context, fatal func(error)) {
	t := time.NewTicker(s.o.Heartbeat)
	defer t.Stop()
	for {
		if err := s.heartbeat(ctx); err != nil {
			fatal(err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.wake:
		}
	}
}

// Run serves the agent until ctx ends (nil) or the token is rejected.
func (s *Supervisor) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var fatalMu sync.Mutex
	var fatalErr error
	fatal := func(err error) {
		fatalMu.Lock()
		fatalErr = err
		fatalMu.Unlock()
		cancel()
	}
	failure := func() error { fatalMu.Lock(); defer fatalMu.Unlock(); return fatalErr }
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); s.heartbeats(ctx, fatal) }()
	defer wg.Wait()
	defer cancel()

	if s.o.Task != "" && !s.taskDone() {
		// The reply has nowhere to go until serve is up.
		if !s.waitReachable(ctx) {
			return failure()
		}
		s.markTaskDone() // before the turn: at most once, like a chat message
		s.o.Log.Printf("running the first task")
		s.handle(ctx, s.o.Task)
	}

	backoff := time.Second
	for ctx.Err() == nil {
		msgs, err := s.recv(ctx)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			if errors.Is(err, control.ErrUnauthorized) {
				s.o.Log.Printf("control token rejected: exiting")
				return err
			}
			s.note(err)
			if !sleep(ctx, backoff) {
				break
			}
			if backoff *= 2; backoff > s.o.MaxBackoff {
				backoff = s.o.MaxBackoff
			}
			continue
		}
		s.note(nil)
		backoff = time.Second
		if len(msgs) > 0 {
			s.handle(ctx, strings.Join(msgs, "\n\n"))
		}
	}
	cancel()
	wg.Wait()
	return failure()
}

func (s *Supervisor) recv(ctx context.Context) ([]string, error) {
	resp, err := control.Do(ctx, s.o.URL, control.Request{Type: "recv", Token: s.o.Token(), Wait: s.o.Wait.String()}, s.o.Wait+5*time.Second)
	if err != nil {
		return nil, err
	}
	var out []string
	if resp.Messages != nil {
		for _, m := range *resp.Messages {
			if m.From == control.FromOperator && strings.TrimSpace(m.Text) != "" {
				out = append(out, m.Text)
			}
		}
	}
	return out, nil
}

// waitReachable returns once a heartbeat gets through (or ctx ends: false).
func (s *Supervisor) waitReachable(ctx context.Context) bool {
	backoff := time.Second
	for ctx.Err() == nil {
		err := control.Send(s.o.URL, s.o.Token(), control.Request{Type: "heartbeat", State: control.StateIdle, Task: "starting"}, 5*time.Second)
		if err == nil || errors.Is(err, control.ErrRejected) && !errors.Is(err, control.ErrUnauthorized) {
			s.note(nil)
			return true
		}
		if errors.Is(err, control.ErrUnauthorized) {
			return false
		}
		s.note(err)
		if !sleep(ctx, backoff) {
			return false
		}
		if backoff *= 2; backoff > s.o.MaxBackoff {
			backoff = s.o.MaxBackoff
		}
	}
	return false
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// handle runs one turn and sends the reply. A failed turn is never retried
// (it may have had side effects); the operator is told, the details stay in
// the log.
func (s *Supervisor) handle(ctx context.Context, prompt string) {
	s.setState(control.StateWorking, "working on a message")
	defer s.setState(control.StateIdle, "waiting for messages")
	tctx, cancel := context.WithTimeout(ctx, s.o.TurnTimeout)
	reply, err := s.o.Driver.Turn(tctx, prompt)
	cancel()
	if ctx.Err() != nil {
		s.o.Log.Printf("stopped during a turn")
		return
	}
	if err != nil {
		s.o.Log.Printf("turn failed: %v", err)
		reply = "(turn failed; see agent.log)"
	}
	s.reply(ctx, FormatReply(reply))
}

// FormatReply makes a driver's reply fit the chat: cleaned, never empty, cut
// at Limit bytes.
func FormatReply(r string) string {
	r = control.CleanText(r)
	if r == "" {
		return "(no output)"
	}
	return Truncate(r, Limit)
}

// reply sends text, retrying a few times when the server is unreachable.
func (s *Supervisor) reply(ctx context.Context, text string) {
	backoff := time.Second
	for i := 0; i < 6 && ctx.Err() == nil; i++ {
		err := control.Send(s.o.URL, s.o.Token(), control.Request{Type: "send", Text: text}, 5*time.Second)
		if err == nil {
			s.note(nil)
			return
		}
		if errors.Is(err, control.ErrRejected) {
			s.o.Log.Printf("reply rejected: %v", err)
			return
		}
		s.note(err)
		if !sleep(ctx, backoff) {
			return
		}
		backoff *= 2
	}
	if ctx.Err() == nil {
		s.o.Log.Printf("could not deliver a reply")
	}
}

const taskMarker = "task-done"

func (s *Supervisor) taskDone() bool {
	_, err := os.Stat(filepath.Join(s.o.Dir, taskMarker))
	return err == nil
}

func (s *Supervisor) markTaskDone() {
	if err := os.WriteFile(filepath.Join(s.o.Dir, taskMarker), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		s.o.Log.Printf("cannot record the first task as done: %v", err)
	}
}
