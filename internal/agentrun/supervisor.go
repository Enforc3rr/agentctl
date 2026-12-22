package agentrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/safefs"
	"github.com/Enforc3rr/agentctl/internal/transcript"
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
	// Schedule repeats Task on a timetable; it replaces the one-time first
	// task. schedule.json in Dir (see WriteScheduleFile) overrides it live.
	Schedule *model.Schedule
	// Clock is the time source of the schedule (default: the real one).
	Clock Clock
	// Recheck is how often the next run is worked out again from the wall
	// clock, for suspend and clock changes (default 30s).
	Recheck time.Duration
	// ControlPoll is how often the control files are looked at (default 1s).
	ControlPoll time.Duration
	// CredDir is the credentials folder as the supervisor sees it; with it a
	// scheduled run waits for renewal when the credentials have expired.
	CredDir string
	// CredWait bounds that wait (default CredWait).
	CredWait time.Duration
	// FailureKey signs the report of why a turn failed (see ReportFailure).
	FailureKey string
	// Secrets returns the values to remove from transcripts (read per run).
	Secrets func() []string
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
	if o.Clock == nil {
		o.Clock = realClock{}
	}
	if o.Recheck <= 0 {
		o.Recheck = 30 * time.Second
	}
	if o.CredDir == "" {
		o.CredDir = os.Getenv("AGENTCTL_CREDENTIALS_DIR") // where the host writes credentials (a container path in Docker)
	}
	if o.CredWait <= 0 {
		o.CredWait = CredWait
	}
	if o.ControlPoll <= 0 {
		o.ControlPoll = time.Second
	}
}

// Supervisor is the loop of one managed agent.
type Supervisor struct {
	o Options

	mu      sync.Mutex
	state   string // idle or working
	task    string
	failed  bool // the control server is currently unreachable
	wake    chan struct{}
	busy    atomic.Bool // a turn is running
	rec     *transcript.Recorder
	spoolMu sync.Mutex
	urlFn   func() string // tests: where the server is right now
	// deltaFn, if set, replaces the delivery of deltas (tests).
	deltaFn func(id, text string, reset bool) error
}

// NewSupervisor returns a supervisor.
func NewSupervisor(o Options) *Supervisor {
	o.defaults()
	rec := transcript.NewRecorder(o.Dir, o.Secrets, o.Log.Printf)
	return &Supervisor{o: o, rec: rec, state: control.StateIdle, task: "waiting for messages", wake: make(chan struct{}, 1)}
}

func (s *Supervisor) url() string {
	if s.urlFn != nil {
		return s.urlFn()
	}
	return s.o.URL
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
	err := control.Send(s.url(), s.o.Token(), control.Request{Type: "heartbeat", State: state, Task: task}, 5*time.Second)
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

	s.rec.SweepInterrupted()
	s.cleanStart()
	if s.resolveSchedule() != nil {
		// The schedule replaces the one-time first task (and a later --off
		// must not make it run).
		s.markTaskDone()
	} else if s.o.Task != "" && !s.taskDone() {
		// The reply has nowhere to go until serve is up.
		if !s.waitReachable(ctx) {
			return failure()
		}
		s.markTaskDone() // before the turn: at most once, like a chat message
		s.o.Log.Printf("running the first task")
		task := s.o.Task
		extra, finish := s.extraPrompt()
		if extra != "" {
			task += "\n\n" + extra
		}
		if s.turn(ctx, task, transcript.KindTask, "", false, true) {
			finish()
		}
	}

	// Three goroutines besides the heartbeat: the chat long poll, the
	// scheduler, and this one, which alone runs turns (so they never overlap
	// and a slow poll never delays a tick).
	chatCh := make(chan []string)
	runCh := make(chan string, 1)
	wg.Add(2)
	go func() { defer wg.Done(); s.poll(ctx, chatCh, fatal) }()
	go func() { defer wg.Done(); s.scheduler(ctx, runCh) }()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case msgs := <-chatCh:
			prompt := strings.Join(msgs, "\n\n")
			finish := func() {}
			if HasHandover(s.o.Dir) && (s.o.Task == "" || (s.taskDone() && s.resolveSchedule() == nil)) {
				// an agent with no task or schedule (or whose first task failed) is told in its next chat turn
				var extra string
				if extra, finish = s.extraPrompt(); extra != "" {
					prompt += "\n\n" + extra
				}
			}
			if s.turn(ctx, prompt, transcript.KindChat, "", false, true) {
				finish()
			}
		case trigger := <-runCh:
			s.runScheduled(ctx, trigger)
		}
	}
	cancel()
	wg.Wait()
	return failure()
}

// poll receives chat messages (the long poll) and hands them to the turn
// loop; it also delivers kept replies first, in order.
func (s *Supervisor) poll(ctx context.Context, out chan<- []string, fatal func(error)) {
	backoff := time.Second
	for ctx.Err() == nil {
		if s.spoolLen() > 0 {
			ok, err := s.flushSpool(ctx)
			if err != nil {
				s.o.Log.Printf("control token rejected: exiting")
				fatal(err)
				return
			}
			if !ok {
				if !sleep(ctx, backoff) {
					return
				}
				if backoff *= 2; backoff > s.o.MaxBackoff {
					backoff = s.o.MaxBackoff
				}
				continue
			}
		}
		// Take messages only while no turn is active; they wait in serve.
		for s.busy.Load() {
			if !sleep(ctx, 50*time.Millisecond) {
				return
			}
		}
		msgs, err := s.recv(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, control.ErrUnauthorized) {
				s.o.Log.Printf("control token rejected: exiting")
				fatal(err)
				return
			}
			s.note(err)
			if !sleep(ctx, backoff) {
				return
			}
			if backoff *= 2; backoff > s.o.MaxBackoff {
				backoff = s.o.MaxBackoff
			}
			continue
		}
		s.note(nil)
		backoff = time.Second
		if len(msgs) > 0 {
			// The batch is out of serve's queue now and only in memory. If a turn
			// started while the poll was in flight, it waits here for the turn
			// loop. If the agent is stopped first, the batch is not run: the
			// operator is told to send it again. A hard kill (no stop) still
			// loses it, as it always did.
			select {
			case out <- msgs:
			case <-ctx.Done():
				s.tellNotHandled(ctx, len(msgs))
				return
			}
		}
	}
}

// tellNotHandled answers, through the normal reply path (with its spool
// fallback), for a batch taken from serve that was never started. It runs
// inside the stop grace period: the poll goroutine is waited for.
func (s *Supervisor) tellNotHandled(ctx context.Context, n int) {
	word := "messages"
	if n == 1 {
		word = "message"
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	s.reply(rctx, fmt.Sprintf("(%d %s not handled: the agent was stopped; send them again)", n, word), "")
}

// cleanStart removes what an earlier run left behind: the old chat-pending.json
// (no longer used; deleted without reading it) and temp files of a write that
// was cut short.
func (s *Supervisor) cleanStart() {
	d, err := safefs.Open(s.o.Dir)
	if err != nil {
		return
	}
	defer d.Close()
	_ = d.Remove("chat-pending.json")
	d.RemoveStaleTemps(time.Minute)
	if t, err := safefs.Open(s.o.Dir, transcript.DirName); err == nil {
		t.RemoveStaleTemps(time.Minute)
		t.Close()
	}
}

func (s *Supervisor) recv(ctx context.Context) ([]string, error) {
	resp, err := control.Do(ctx, s.url(), control.Request{Type: "recv", Token: s.o.Token(), Wait: s.o.Wait.String()}, s.o.Wait+5*time.Second)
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
		err := control.Send(s.url(), s.o.Token(), control.Request{Type: "heartbeat", State: control.StateIdle, Task: "starting"}, 5*time.Second)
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

// turn runs one turn and records it. A chat or first-task turn (toChat) sends
// the reply to the chat; a scheduled one leaves it in the transcript. A failed
// turn is never retried (it may have had side effects); the operator is told,
// the details stay in the log and the transcript. fresh runs it in a new
// session that leaves the chat session alone.
func (s *Supervisor) turn(ctx context.Context, prompt, kind, trigger string, fresh, toChat bool) (completed bool) {
	s.busy.Store(true)
	defer s.busy.Store(false)
	what := "working on a message"
	if kind == transcript.KindSchedule {
		what = "scheduled run"
	}
	s.setState(control.StateWorking, what)
	defer s.setState(control.StateIdle, "waiting for messages")
	run := s.rec.Begin(kind, trigger)
	run.Prompt(prompt)
	tctx, cancel := context.WithTimeout(transcript.WithRun(ctx, run), s.o.TurnTimeout)
	if fresh {
		tctx = WithFresh(tctx)
	}
	var reply, streamID string
	var err error
	sd, canStream := s.o.Driver.(StreamDriver)
	if canStream && toChat {
		st := NewStreamer(s.deltaSender())
		reply, err = sd.TurnStream(tctx, prompt, st)
		st.Close() // before the final message, which must come after the last delta
		streamID = st.ID()
	} else if canStream {
		reply, err = sd.TurnStream(tctx, prompt, nil)
	} else {
		reply, err = s.o.Driver.Turn(tctx, prompt)
	}
	cancel()
	switch {
	case ctx.Err() != nil:
		run.End(transcript.StatusInterrupted, "", "stopped during a turn")
		s.o.Log.Printf("stopped during a turn")
		return false
	case err != nil:
		run.Error(err.Error())
		run.End(transcript.StatusFailed, "", err.Error())
		ReportFailure(s.o.Dir, s.o.FailureKey, err.Error(), time.Now())
		s.o.Log.Printf("turn failed: %v", err)
		reply = "(turn failed; see agent.log)"
	default:
		run.Reply(reply)
		level := ""
		if kind == transcript.KindSchedule {
			level = transcript.ParseLevel(reply)
		}
		run.End(transcript.StatusCompleted, level, transcript.Summarize(reply))
		completed = true
	}
	if toChat {
		s.reply(ctx, FormatReply(reply), streamID)
	}
	return completed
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

// reply sends text. If it cannot be delivered right away (serve is down), it
// is spooled to a file in the agent's folder and sent, in order, before any new
// message is taken (see flushSpool). A reply is never dropped for being late.
func (s *Supervisor) reply(ctx context.Context, text, streamID string) {
	if s.spoolLen() == 0 {
		backoff := 500 * time.Millisecond
		for i := 0; i < 3 && ctx.Err() == nil; i++ {
			err := control.Send(s.url(), s.o.Token(), control.Request{Type: "send", Text: text, Stream: streamID}, 5*time.Second)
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
				break
			}
			backoff *= 2
		}
	}
	s.spoolAdd(text)
	s.o.Log.Printf("reply kept to send when the control server is back")
}

const spoolFile = "reply-spool.jsonl"

func (s *Supervisor) spoolPath() string { return filepath.Join(s.o.Dir, spoolFile) }

func (s *Supervisor) spoolRead() []string {
	b, err := os.ReadFile(s.spoolPath())
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		var t string
		if line != "" && json.Unmarshal([]byte(line), &t) == nil {
			out = append(out, t)
		}
	}
	return out
}

func (s *Supervisor) spoolLen() int {
	s.spoolMu.Lock()
	defer s.spoolMu.Unlock()
	return len(s.spoolRead())
}

func (s *Supervisor) spoolWrite(items []string) {
	if len(items) == 0 {
		_ = os.Remove(s.spoolPath())
		return
	}
	var b bytes.Buffer
	for _, t := range items {
		l, _ := json.Marshal(t)
		b.Write(l)
		b.WriteByte('\n')
	}
	if err := writeFileAtomic(s.spoolPath(), b.Bytes()); err != nil {
		s.o.Log.Printf("cannot keep the reply: %v", err)
	}
}

func (s *Supervisor) spoolAdd(text string) {
	s.spoolMu.Lock()
	defer s.spoolMu.Unlock()
	s.spoolWrite(append(s.spoolRead(), text))
}

// flushSpool sends the kept replies in order. It returns false (and keeps the
// rest) at the first one that cannot be delivered; err is set when the token
// is rejected.
func (s *Supervisor) flushSpool(ctx context.Context) (ok bool, err error) {
	s.spoolMu.Lock()
	defer s.spoolMu.Unlock()
	items := s.spoolRead()
	for len(items) > 0 {
		e := control.Send(s.url(), s.o.Token(), control.Request{Type: "send", Text: items[0]}, 5*time.Second)
		switch {
		case e == nil:
			s.note(nil)
		case errors.Is(e, control.ErrUnauthorized):
			return false, e
		case errors.Is(e, control.ErrRejected):
			s.o.Log.Printf("kept reply rejected, dropping it: %v", e)
		default:
			if ctx.Err() == nil {
				s.note(e)
			}
			s.spoolWrite(items)
			return false, nil
		}
		items = items[1:]
		s.spoolWrite(items)
	}
	return true, nil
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
