package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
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
		if worst > 2*time.Second {
			t.Errorf("socket unavailable for %v during the handover", worst)
		}
	}()
	if err := a.HandOver(exe); err != nil {
		stop.Store(1)
		wg.Wait()
		t.Fatal(err)
	}
	stop.Store(1)
	wg.Wait()
	st := a.ServeState()
	if st.Mode != "running" || st.PID == 0 || st.PID == os.Getpid() {
		t.Fatalf("after handover: %+v", st)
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
