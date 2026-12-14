package cli

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

func shortWorkspace(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(dir, "id.txt"))
	t.Setenv("AGENTCTL_IDENTITY", "")
	t.Setenv("AGENTCTL_CACHE_DIR", filepath.Join(dir, "cache"))
	ws := filepath.Join(dir, "ws")
	if _, err := workspace.Init(ws, "test", "tester"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_WORKSPACE", ws)
	return ws
}

// TestServeListenHeartbeatAndReply runs `agentctl serve --listen` in process
// and uses the agent-side commands over tls:// with a pinned CA.
func TestServeListenHeartbeatAndReply(t *testing.T) {
	shortWorkspace(t)
	if _, _, err := run(t, "agent", "create", "bot", "--kind", "custom", "--runtime", "none"); err != nil {
		t.Fatal(err)
	}
	a, err := app.Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Load()
	id := st.Agents[0].ID
	tok, _ := control.NewToken()
	if err := a.ControlTokens().Set(id, tok); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	errb := &syncBuf{}
	root := NewRoot()
	root.SetOut(&syncBuf{})
	root.SetErr(errb)
	root.SetArgs([]string{"--yes", "serve", "--listen", "127.0.0.1:0", "--tls-host", "agents.example.test"})
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("serve did not stop")
		}
	}()
	var url string
	re := regexp.MustCompile(`tls://(127\.0\.0\.1:\d+)`)
	for i := 0; i < 200 && url == ""; i++ {
		if m := re.FindStringSubmatch(errb.String()); m != nil {
			url = "tls://" + m[1]
			break
		}
		select {
		case err := <-done:
			t.Fatalf("serve exited early: %v\n%s", err, errb.String())
		case <-time.After(50 * time.Millisecond):
		}
	}
	if url == "" {
		t.Fatalf("no listening line:\n%s", errb.String())
	}

	// `serve ca` prints the CA and its fingerprint
	out, errOut, err := run(t, "serve", "ca")
	if err != nil || !strings.Contains(out, "BEGIN CERTIFICATE") || strings.Contains(out, "PRIVATE") || !strings.Contains(errOut, "SHA-256 fingerprint: ") {
		t.Fatalf("serve ca = %q %q %v", out, errOut, err)
	}
	fp, _, _ := run(t, "serve", "ca", "--fingerprint")
	fp = strings.TrimSpace(fp)
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("AGENTCTL_CONTROL_URL", url)
	t.Setenv("AGENTCTL_AGENT_TOKEN", tok)
	t.Setenv("AGENTCTL_AGENT_TOKEN_FILE", "")
	t.Setenv("AGENTCTL_CREDENTIALS_DIR", "")
	t.Setenv(control.CAEnv, "")
	t.Setenv(control.CAPinEnv, "")

	// no pin: refused, and heartbeat --every does not retry forever
	if _, _, err := run(t, "heartbeat"); err == nil || !strings.Contains(err.Error(), "pinned CA") {
		t.Fatalf("no pin: %v", err)
	}
	if _, _, err := run(t, "heartbeat", "--every", "50ms"); err == nil || !strings.Contains(err.Error(), "pinned CA") {
		t.Fatalf("--every without a pin should end: %v", err)
	}
	t.Setenv(control.CAPinEnv, strings.Repeat("0", 64))
	if _, _, err := run(t, "heartbeat"); err == nil {
		t.Fatal("wrong fingerprint accepted")
	}

	for _, pin := range []struct{ env, val string }{{control.CAEnv, caFile}, {control.CAPinEnv, fp}} {
		t.Setenv(control.CAEnv, "")
		t.Setenv(control.CAPinEnv, "")
		t.Setenv(pin.env, pin.val)
		if _, _, err := run(t, "heartbeat", "--state", "working", "--task", "over tls "+pin.env); err != nil {
			t.Fatalf("%s: %v", pin.env, err)
		}
	}
	hbs, _ := a.HeartbeatStore().All()
	if h := hbs[id]; h.State != "working" || !strings.HasPrefix(h.Task, "over tls") {
		t.Fatalf("heartbeat = %+v", h)
	}

	// token-file rotation works over tls: the file wins over the stale env
	tokFile := filepath.Join(t.TempDir(), "control-token")
	tok2, _ := control.NewToken()
	if err := a.ControlTokens().Set(id, tok2); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokFile, []byte(tok2+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_AGENT_TOKEN_FILE", tokFile)
	t.Setenv("AGENTCTL_AGENT_TOKEN", "stale")
	if _, _, err := run(t, "heartbeat", "--state", "idle"); err != nil {
		t.Fatalf("token file over tls: %v", err)
	}

	// chat: a reply and a streamed reply arrive in the conversation
	if _, _, err := run(t, "reply", "hello over tls"); err != nil {
		t.Fatal(err)
	}
	msgs, err := a.ChatStore().After(id, "", control.FromAgent)
	if err != nil || len(msgs) != 1 || msgs[0].Text != "hello over tls" {
		t.Fatalf("messages = %+v %v", msgs, err)
	}
	root2 := NewRoot()
	root2.SetIn(strings.NewReader("streamed text"))
	root2.SetOut(&syncBuf{})
	root2.SetErr(&syncBuf{})
	root2.SetArgs([]string{"reply", "--stream"})
	if err := root2.Execute(); err != nil {
		t.Fatal(err)
	}
	if msgs, _ = a.ChatStore().After(id, "", control.FromAgent); len(msgs) != 2 || msgs[1].Text != "streamed text" {
		t.Fatalf("messages after stream = %+v", msgs)
	}
	// the operator writes on the local socket; the agent reads it over tls
	if _, err := a.ChatCall(context.Background(), control.Request{Type: "chat.send", Agent: "bot", Text: "ping"}, 0); err != nil {
		t.Fatal(err)
	}
	if out, _, err := run(t, "inbox"); err != nil || !strings.Contains(out, "ping") {
		t.Fatalf("inbox = %q %v", out, err)
	}

	// doctor reports the listener from config
	if _, _, err := run(t, "config", "set", "control.listen", ":7443"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "config", "set", "control.tls_hosts", "[agents.example.test]"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "config", "set", "control.listen", "nonsense"); err == nil {
		t.Fatal("bad control.listen accepted")
	}
	res := checkListener(mustApp(t), time.Now())
	var all []string
	warned := false
	for _, r := range res {
		all = append(all, r.Check+": "+r.Message)
		warned = warned || r.Status == docWarn && strings.Contains(r.Message, "every network interface")
	}
	j := strings.Join(all, "\n")
	if !strings.Contains(j, ":7443, CA sha256:") || !strings.Contains(j, "agents.example.test") || !warned {
		t.Fatalf("doctor listener = %s", j)
	}
	// a control section committed in agentctl.yaml is ignored, with a warning
	if mustApp(t).WS.LiveControl().Listen != ":7443" {
		t.Fatal("config set did not store control.listen per machine")
	}
}

func mustApp(t *testing.T) *app.App {
	t.Helper()
	a, err := app.Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestDoctorListenerOff(t *testing.T) {
	setup(t)
	res := checkListener(mustApp(t), time.Now())
	if len(res) != 1 || res[0].Status != docInfo || !strings.Contains(res[0].Message, "no network listener") {
		t.Fatalf("doctor = %+v", res)
	}
}

func TestServeTLSFlagsNeedListen(t *testing.T) {
	setup(t)
	if _, _, err := run(t, "serve", "--tls-host", "x"); err == nil || !strings.Contains(err.Error(), "--listen") {
		t.Fatalf("err = %v", err)
	}
}

func TestControlYAMLIgnored(t *testing.T) {
	ws := shortWorkspace(t)
	p := filepath.Join(ws, "agentctl.yaml")
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(p, append(b, []byte("control:\n  listen: \":9999\"\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	a := mustApp(t)
	if a.WS.LiveControl().Listen != "" || !a.WS.IgnoredControl() {
		t.Fatal("a listen address from the committed config was honoured")
	}
	res := checkListener(a, time.Now())
	if len(res) < 2 || res[0].Status != docWarn || !strings.Contains(res[0].Message, "ignored") {
		t.Fatalf("doctor = %+v", res)
	}
	_ = a
}

func TestServeBYOCertNeedsCA(t *testing.T) {
	setup(t)
	if _, _, err := run(t, "serve", "--listen", "127.0.0.1:0", "--tls-cert", "x.pem", "--tls-key", "x.key"); err == nil || !strings.Contains(err.Error(), "--tls-ca") {
		t.Fatalf("err = %v", err)
	}
}
