package agentrun

import (
	"context"
	"crypto/tls"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
)

// Restarting serve (plan 0048: the listener setup restarts the built-in one)
// does not lose a connected agent: its poll fails, it backs off and connects
// again by itself, a reply made while serve was down is kept and delivered
// afterwards, and chat messages are on disk so none is lost.
func TestSupervisorSurvivesAServeRestart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket for the local listener")
	}
	dir, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	cs := &control.CertStore{Dir: filepath.Join(dir, "tls")}
	if _, err := cs.Certificate(); err != nil {
		t.Fatal(err)
	}
	tok, _ := control.NewToken()
	tokens := &control.Tokens{Path: filepath.Join(dir, "t.json")}
	_ = tokens.Set("ag_a", tok)
	chat := &control.Chat{Dir: filepath.Join(dir, "chat")}

	// serve starts the way the built-in one does: same state on disk, same address
	var addr string
	var gen int
	start := func() (stop func()) {
		gen++
		srv := control.NewServer(filepath.Join(dir, "c"+string(rune('0'+gen))+".sock"), tokens, &control.Store{Path: filepath.Join(dir, "hb.json")}, nil)
		srv.EnableChat(chat, control.HashToken("op"), func(string) (string, error) { return "ag_a", nil })
		ln, err := srv.Listen()
		if err != nil {
			t.Fatal(err)
		}
		listen := "127.0.0.1:0"
		if addr != "" {
			listen = addr
		}
		var tl net.Listener
		for i := 0; ; i++ {
			if tl, err = tls.Listen("tcp", listen, control.ServerConfig(cs.Certificate)); err == nil {
				break
			}
			if i > 50 {
				t.Fatal(err)
			}
			time.Sleep(50 * time.Millisecond)
		}
		addr = tl.Addr().String()
		srv.Remote = tl
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { _ = srv.Serve(ctx, ln); close(done) }()
		return func() { cancel(); <-done }
	}
	stop1 := start()
	defer func() { stop1() }()
	t.Setenv(control.CAEnv, cs.CAPath())
	t.Setenv(control.CAPinEnv, "")

	e := &env{chat: chat, dir: dir}
	release := make(chan struct{})
	inTurn := make(chan struct{}, 4)
	drv := &fakeDriver{fn: func(p string) (string, error) {
		if p == "two" {
			inTurn <- struct{}{}
			<-release
		}
		return "echo: " + p, nil
	}}
	stopSup, _, _ := startSup(t, Options{URL: "tls://" + addr, Token: func() string { return tok }, Dir: dir, Driver: drv})
	defer stopSup()

	e.say(t, "one")
	if got := e.agentSays(t, 1); got != "echo: one" {
		t.Fatalf("reply = %q", got)
	}
	// a turn is running when serve goes down; its reply is made while it is down
	e.say(t, "two")
	<-inTurn
	stop1()
	stop1 = func() {}
	close(release)
	time.Sleep(300 * time.Millisecond)
	stop2 := start()
	defer stop2()
	if got := e.agentSays(t, 2); got != "echo: two" {
		t.Fatalf("a reply made while serve was down was lost: %q", got)
	}
	// and the connection works again for new messages, with no restart of the agent
	e.say(t, "three")
	if got := e.agentSays(t, 3); got != "echo: three" {
		t.Fatalf("after the restart: %q", got)
	}
}
