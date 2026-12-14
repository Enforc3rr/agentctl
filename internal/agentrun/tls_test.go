package agentrun

import (
	"context"
	"crypto/tls"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/control"
)

// The supervisor of a managed agent works over tls:// with a pinned CA.
func TestSupervisorOverTLS(t *testing.T) {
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
	srv := control.NewServer(filepath.Join(dir, "c.sock"), tokens, &control.Store{Path: filepath.Join(dir, "hb.json")}, nil)
	srv.EnableChat(chat, control.HashToken("op"), func(string) (string, error) { return "ag_a", nil })
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	tl, err := tls.Listen("tcp", "127.0.0.1:0", control.ServerConfig(cs.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	srv.Remote = tl
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = srv.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	t.Setenv(control.CAEnv, cs.CAPath())
	t.Setenv(control.CAPinEnv, "")

	e := &env{chat: chat, dir: dir}
	drv := &fakeDriver{fn: func(p string) (string, error) { return "echo: " + p, nil }}
	stop, _, _ := startSup(t, Options{URL: "tls://" + tl.Addr().String(), Token: func() string { return tok }, Dir: dir, Driver: drv})
	e.say(t, "over tls")
	if got := e.agentSays(t, 1); got != "echo: over tls" {
		t.Fatalf("reply = %q", got)
	}
	hbs, _ := (&control.Store{Path: filepath.Join(dir, "hb.json")}).All()
	if _, ok := hbs["ag_a"]; !ok {
		t.Fatal("supervisor did not clock in over tls")
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
