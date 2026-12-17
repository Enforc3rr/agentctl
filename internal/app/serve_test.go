package app

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

func TestBuiltinServeStartStop(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("unix sockets and flock")
	}
	a := newApp(t)
	if st := a.ServeState(); st.Mode != "off" {
		t.Fatalf("before start: %+v", st)
	}
	var logs []string
	var mu sync.Mutex
	b, err := a.StartBuiltinServe(func(f string, args ...any) { mu.Lock(); logs = append(logs, f); mu.Unlock() })
	if err != nil {
		t.Fatal(err)
	}
	if st := a.ServeState(); st.Mode != "built-in" || st.PID != os.Getpid() {
		t.Fatalf("running: %+v", st)
	}
	// A second serve (as `agentctl serve` would) is refused by the lock.
	if _, err := a.ServeLock(); err == nil {
		t.Fatal("second serve got the lock")
	}
	// Chat works against it: the operator token is written.
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "bot", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ChatCall(context.Background(), control.Request{Type: "chat.history", Agent: "bot"}, 0); err != nil {
		t.Fatalf("chat.history: %v", err)
	}
	// Another App on the same workspace sees a running serve with our pid.
	other := &App{WS: a.WS, Ctx: context.Background()}
	if st := other.ServeState(); st.Mode != "running" || st.PID != os.Getpid() {
		t.Fatalf("seen from outside: %+v", st)
	}
	b.Stop()
	b.Stop() // twice is fine
	if st := a.ServeState(); st.Mode != "off" {
		t.Fatalf("after stop: %+v", st)
	}
	if _, err := os.Stat(a.WS.LocalPath("control.sock")); err == nil {
		t.Fatal("socket left behind")
	}
	if _, err := os.Stat(a.OperatorTokenPath()); err == nil {
		t.Fatal("operator token left behind")
	}
	// It can start again, and a stale pid file does not matter.
	b2, err := a.StartBuiltinServe(nil)
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	b2.Stop()
}

func TestBuiltinServeRefusedWhenOneRuns(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("flock")
	}
	a := newApp(t)
	unlock, err := a.ServeLock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := a.StartBuiltinServe(nil); err == nil {
		t.Fatal("started while another serve holds the lock")
	}
}

// TestHandOverKeepsSocketAvailable builds the real binary and hands the
// in-process server to a detached `agentctl serve`, probing the socket all
// the time.
func TestHandOverKeepsSocketAvailable(t *testing.T) {
	t.Run("socket only", func(t *testing.T) { handOver(t, false) })
	t.Run("with control.listen", func(t *testing.T) { handOver(t, true) })
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func handOver(t *testing.T, withListen bool) {
	if goruntime.GOOS == "windows" {
		t.Skip("unix only")
	}
	if testing.Short() {
		t.Skip("builds the binary")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool")
	}
	a := newApp(t)
	exe := filepath.Join(filepath.Dir(a.WS.Dir), "agentctl-bin")
	build := exec.Command(goBin, "build", "-o", exe, "github.com/Enforc3rr/agentctl/cmd/agentctl")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "bot", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	addr := ""
	if withListen {
		addr = freeAddr(t)
		if err := a.WS.UpdateControl(func(c *workspace.ControlConfig) error { c.Listen = addr; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.StartBuiltinServe(nil); err != nil {
		t.Fatal(err)
	}
	var stop, fails, probes atomic.Int64
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		var gap time.Time
		var worst time.Duration
		for stop.Load() == 0 {
			if _, err := control.Do(context.Background(), control.URL(a.ControlSocket()), control.Request{Type: "none"}, time.Second); err != nil && err.Error() != "" && !isServerAnswer(err) {
				if gap.IsZero() {
					gap = time.Now()
				}
				fails.Add(1)
			} else if !gap.IsZero() {
				if d := time.Since(gap); d > worst {
					worst = d
				}
				gap = time.Time{}
			}
			probes.Add(1)
			time.Sleep(5 * time.Millisecond)
		}
		t.Logf("probes=%d failed=%d worst gap=%v", probes.Load(), fails.Load(), worst)
		// A broken handover leaves the socket gone for seconds. Loaded CI
		// runners showed gaps up to ~0.7s on a working one, so allow 2s.
		if worst > 2*time.Second {
			t.Errorf("socket unavailable for %v during the handover", worst)
		}
	}()
	if err := a.HandOver(exe); err != nil {
		stop.Store(1)
		wg.Wait()
		lg, _ := os.ReadFile(a.WS.LocalPath("serve.log"))
		t.Fatalf("%v\nserve.log:\n%s", err, lg)
	}
	stop.Store(1)
	wg.Wait()
	st := a.ServeState()
	if st.Mode != "running" || st.PID == 0 || st.PID == os.Getpid() {
		t.Fatalf("after handover: %+v", st)
	}
	if withListen && !tcpAnswers(addr) {
		t.Fatalf("the successor does not listen on %s", addr)
	}
	t.Cleanup(func() {
		if p, err := os.FindProcess(st.PID); err == nil {
			_ = p.Kill()
		}
	})
	// The new server answers operator requests with its own token.
	if _, err := a.ChatCall(context.Background(), control.Request{Type: "chat.history", Agent: "bot"}, 0); err != nil {
		t.Fatalf("chat after handover: %v", err)
	}
	if fi, err := os.Stat(a.WS.LocalPath("serve.log")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("serve.log: %v %v", fi, err)
	}
}

// isServerAnswer is true for errors that prove a server answered (it just
// refused the request), as opposed to being unreachable.
func isServerAnswer(err error) bool {
	s := err.Error()
	return !strings.Contains(s, "cannot reach")
}

// The lock comes before any bind: while another serve holds it, a start with
// control.listen set must leave the port free.
func TestServeLockTakenBeforeBinding(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("unix sockets")
	}
	a := newApp(t)
	addr := freeAddr(t)
	if err := a.WS.UpdateControl(func(c *workspace.ControlConfig) error { c.Listen = addr; return nil }); err != nil {
		t.Fatal(err)
	}
	held, err := a.HoldServeLock(0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.StartBuiltinServe(nil); err == nil {
		t.Fatal("started while the lock is held")
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("the failed start left the port bound: %v", err)
	}
	l.Close()
	// A waiting taker gets the lock once it is released.
	got := make(chan error, 1)
	go func() {
		h, err := a.HoldServeLock(5 * time.Second)
		if err == nil {
			h.Release()
		}
		got <- err
	}()
	time.Sleep(100 * time.Millisecond)
	held.Release()
	if err := <-got; err != nil {
		t.Fatalf("waiting taker: %v", err)
	}
}

func TestServePIDIgnoresStaleAndReused(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("unix sockets")
	}
	a := newApp(t)
	b, err := a.StartBuiltinServe(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	other := &App{WS: a.WS, Ctx: context.Background()}
	if st := other.ServeState(); st.Mode != "running" || st.PID != os.Getpid() {
		t.Fatalf("state = %+v", st)
	}
	pidFile := a.WS.LocalPath("serve.pid")
	// A dead pid is not shown.
	os.WriteFile(pidFile, []byte("999999 1\n"), 0o600)
	if st := other.ServeState(); st.Mode != "running" || st.PID != 0 {
		t.Fatalf("dead pid shown: %+v", st)
	}
	// A live pid with another start time (a reused pid) is not shown either.
	if goruntime.GOOS == "linux" {
		os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())+" 12345\n"), 0o600)
		if st := other.ServeState(); st.PID != 0 {
			t.Fatalf("reused pid shown: %+v", st)
		}
	}
}

// ServeState must not take serve.lock: a serve starting at that moment would fail.
func TestServeStateDoesNotTakeTheLock(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("unix sockets")
	}
	a := newApp(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			a.ServeState()
		}
	}()
	for i := 0; i < 50; i++ {
		h, err := a.HoldServeLock(0)
		if err != nil {
			t.Fatalf("lock refused while only probing: %v", err)
		}
		h.Release()
	}
	<-done
}
