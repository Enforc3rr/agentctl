package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
)

const servePIDFile = "serve.pid"

// BuiltinServe is the control server running inside this process (the TUI
// starts one when no `agentctl serve` runs). It does what `agentctl serve`
// does but never prints: messages go to the logf given to StartBuiltinServe.
type BuiltinServe struct {
	a      *App
	srv    *control.Server
	cancel context.CancelFunc
	done   chan struct{}  // Serve returned
	loop   sync.WaitGroup // the silence check
	tok    string
	once   sync.Once
	// Banner describes the network listener, if control.json enables one.
	Banner string
}

// StartBuiltinServe starts the control server in this process. It fails like
// `agentctl serve` does when another one holds the lock. logf may be nil.
func (a *App) StartBuiltinServe(logf func(format string, args ...any)) (*BuiltinServe, error) {
	if b := a.getBuiltin(); b != nil {
		return b, nil
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if err := os.MkdirAll(a.WS.LocalPath(), 0o700); err != nil {
		return nil, err
	}
	srv := control.NewServer(a.ControlSocket(), a.ControlTokens(), a.HeartbeatStore(), func(id string) error {
		err := a.RecordFirstClockIn(id)
		if err != nil {
			logf("could not audit first clock-in (will retry on the next heartbeat): %v", err)
		}
		return err
	})
	srv.Lock = a.ServeLock
	b := &BuiltinServe{a: a, srv: srv, done: make(chan struct{})}
	// The per-machine listener setting (control.json) applies as in serve.
	if cc := a.WS.LiveControl(); cc.Listen != "" {
		tl, banner, err := NetworkListener(a, cc.Listen, cc.TLSCert, cc.TLSKey, cc.TLSCA, nil)
		if err != nil {
			return nil, err
		}
		srv.Remote, b.Banner = tl, banner
		srv.Logf = logf
	}
	ln, err := srv.Listen()
	if err != nil {
		if srv.Remote != nil {
			srv.Remote.Close()
		}
		return nil, err
	}
	if b.tok, err = control.NewOperatorToken(a.OperatorTokenPath()); err != nil {
		ln.Close()
		if srv.Remote != nil {
			srv.Remote.Close()
		}
		// Listen took the lock and the socket: Serve with a dead context
		// releases both.
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_ = srv.Serve(ctx, ln)
		return nil, err
	}
	srv.EnableChat(a.ChatStore(), control.HashToken(b.tok), a.ResolveAgentID)
	if err := a.ControlTokens().Prune(); err != nil {
		logf("could not drop expired tokens: %v", err)
	}
	a.ServeStart = time.Now()
	ctx, cancel := context.WithCancel(a.baseCtx())
	b.cancel = cancel
	b.loop.Add(1)
	go func() {
		defer b.loop.Done()
		for {
			if err := a.CheckSilence(); err != nil {
				logf("silence check failed (will retry): %v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(a.WS.LiveClockIn().IntervalDuration()):
			}
		}
	}()
	go func() {
		defer close(b.done)
		_ = srv.Serve(ctx, ln)
	}()
	a.setBuiltin(b, nil)
	return b, nil
}

func (a *App) getBuiltin() *BuiltinServe {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.builtin
}

// setBuiltin stores b; with b nil it clears the field if it still holds old.
func (a *App) setBuiltin(b, old *BuiltinServe) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if b == nil && a.builtin != old {
		return
	}
	a.builtin = b
}

// HasBuiltinServe reports whether this process runs the control server.
func (a *App) HasBuiltinServe() bool { return a.getBuiltin() != nil }

func (a *App) baseCtx() context.Context {
	// The server must outlive a command's context: it ends with Stop.
	return context.Background()
}

// Stop shuts the server down and waits until the socket and the lock are
// released. It is safe to call twice.
func (b *BuiltinServe) Stop() {
	b.once.Do(func() {
		// Remove our operator token while we still hold the lock: a successor
		// writes its own only after it has the lock, so this never deletes
		// theirs.
		if cur, err := os.ReadFile(b.a.OperatorTokenPath()); err == nil && strings.TrimSpace(string(cur)) == b.tok {
			_ = os.Remove(b.a.OperatorTokenPath())
		}
		b.cancel()
		<-b.done
		b.loop.Wait()
		b.a.setBuiltin(nil, b)
	})
}

// ServeStatus is what ServeState reports.
type ServeStatus struct {
	// Mode is "built-in" (this process), "running" (another process) or "off".
	Mode string
	PID  int // for "running", 0 if unknown
}

// ServeState says whether a control server runs for this workspace. It
// checks the serve lock and the socket the way serve's own start-up does.
func (a *App) ServeState() ServeStatus {
	if a.getBuiltin() != nil {
		return ServeStatus{Mode: "built-in", PID: os.Getpid()}
	}
	held := false
	if unlock, ok, err := a.WS.TryLocalLock("serve.lock"); err == nil {
		if ok {
			unlock()
		} else {
			held = true
		}
	}
	if !held {
		if control.CheckSocketPath(a.ControlSocket()) != nil {
			return ServeStatus{Mode: "off"}
		}
		c, err := net.DialTimeout("unix", a.ControlSocket(), 300*time.Millisecond)
		if err != nil {
			return ServeStatus{Mode: "off"}
		}
		c.Close()
	}
	pid := 0
	if b, err := os.ReadFile(a.WS.LocalPath(servePIDFile)); err == nil {
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	return ServeStatus{Mode: "running", PID: pid}
}

// ServeLockWait is ServeLock that retries for up to wait before giving up,
// for a serve that takes over from another one that is shutting down.
func (a *App) ServeLockWait(wait time.Duration) func() (func(), error) {
	return func() (func(), error) {
		deadline := time.Now().Add(wait)
		for {
			unlock, err := a.ServeLock()
			if err == nil || time.Now().After(deadline) {
				return unlock, err
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
}

// HandOver keeps serving after this process is done with its built-in
// server: it starts a detached `exe serve` (own session, log in
// .agentctl/serve.log) that waits for the lock, then stops the in-process
// server, which releases the lock and the socket, and waits until the new one
// answers. If the detached one dies at once the built-in server keeps
// running and an error is returned.
func (a *App) HandOver(exe string) error {
	b := a.getBuiltin()
	if b == nil {
		return errors.New("no built-in serve to hand over")
	}
	logFile, err := os.OpenFile(a.WS.LocalPath("serve.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close()
	cmd := exec.Command(exe, "serve", "--wait-lock", "20s")
	cmd.Dir = a.WS.Dir
	cmd.Env = append(os.Environ(), "AGENTCTL_WORKSPACE="+a.WS.Dir)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start the background serve: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err := <-exited:
		return fmt.Errorf("the background serve exited at once (%v): see %s", err, a.WS.LocalPath("serve.log"))
	case <-time.After(300 * time.Millisecond):
	}
	b.Stop()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-exited:
			return fmt.Errorf("the background serve stopped (%v): see %s", err, a.WS.LocalPath("serve.log"))
		default:
		}
		if c, err := net.DialTimeout("unix", a.ControlSocket(), 200*time.Millisecond); err == nil {
			c.Close()
			return nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	return fmt.Errorf("the background serve did not come up: see %s", a.WS.LocalPath("serve.log"))
}

// NetworkListener opens the TLS listener on addr and returns a one-line
// description. Without --tls-cert it creates (or renews) the CA and server
// certificate first, so a problem shows before serve starts.
func NetworkListener(a *App, addr, certFile, keyFile, caFile string, hosts []string) (net.Listener, string, error) {
	if err := control.CheckListenAddr(addr); err != nil {
		return nil, "", fmt.Errorf("--listen: %w", err)
	}
	var get func() (*tls.Certificate, error)
	var desc string
	switch {
	case certFile != "" || keyFile != "" || caFile != "":
		if certFile == "" || keyFile == "" || caFile == "" {
			return nil, "", errors.New("--tls-cert, --tls-key and --tls-ca go together (clients and docker agents pin the CA that signed the certificate)")
		}
		g, caPEM, err := control.StaticCertificate(certFile, keyFile, caFile)
		if err != nil {
			return nil, "", err
		}
		cas, _ := control.ParseCerts(caPEM)
		get, desc = g, "your certificate "+certFile+" (not renewed by agentctl), CA sha256:"+control.Fingerprint(cas[0])
	default:
		cs := a.CertStore(hosts...)
		if _, err := cs.Certificate(); err != nil {
			return nil, "", fmt.Errorf("could not prepare the TLS certificate: %w", err)
		}
		info, err := cs.Info()
		if err != nil {
			return nil, "", err
		}
		get, desc = cs.Certificate, "CA sha256:"+info.Fingerprint+" (print it with `agentctl serve ca`)"
	}
	tl, err := tls.Listen("tcp", addr, control.ServerConfig(get))
	if err != nil {
		return nil, "", err
	}
	line := "agentctl serve: listening on tls://" + tl.Addr().String() + " (TLS 1.3, agent requests only), " + desc
	if control.Unspecified(addr) {
		line += "\nwarning: " + addr + " listens on every network interface. Restrict who can reach this port with a firewall (docs/remote-agents.md), or bind one address, e.g. the docker bridge address."
	}
	return tl, line, nil
}

// StopBuiltinServe stops the in-process server, if any.
func (a *App) StopBuiltinServe() {
	if b := a.getBuiltin(); b != nil {
		b.Stop()
	}
}
