package cli

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/alerts"
	"github.com/Enforc3rr/agentctl/internal/app"
)

const cliHookSecret = "/services/T0/B0/CLISECRETXYZ"

// runStdin is run with a stdin.
func runStdin(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	root := NewRoot()
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(append([]string{"--yes"}, args...))
	err := root.Execute()
	return out.String(), errb.String(), err
}

func TestAlertCommands(t *testing.T) {
	setup(t)
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
	}))
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	old := app.AlertSender
	app.AlertSender = func() *alerts.Sender {
		return &alerts.Sender{TLS: &tls.Config{RootCAs: pool}, Sleep: func(context.Context, time.Duration) {}}
	}
	defer func() { app.AlertSender = old }()
	url := srv.URL + cliHookSecret

	if _, _, err := run(t, "agent", "create", "mon", "--kind", "codex", "--task", "check the VMs", "--every", "5m"); err != nil {
		t.Fatal(err)
	}
	var all []string
	collect := func(out, errs string) { all = append(all, out, errs) }

	// the URL is never an argument; a name that is a URL is refused without echoing it
	if o, e, err := runStdin(t, url+"\n", "alert", "webhook", "add", url, "--kind", "slack"); err == nil || strings.Contains(err.Error(), "CLISECRETXYZ") {
		t.Fatalf("a URL as the name: %v", err)
	} else {
		collect(o, e)
	}
	if _, _, err := runStdin(t, url, "alert", "webhook", "add", "slack-ops"); err == nil {
		t.Fatal("no --kind accepted")
	}
	if _, _, err := runStdin(t, "http://plain.example/x", "alert", "webhook", "add", "slack-ops", "--kind", "slack"); err == nil {
		t.Fatal("an http URL accepted")
	}
	o, e, err := runStdin(t, url+"\n", "alert", "webhook", "add", "slack-ops", "--kind", "slack", "--allow-private")
	collect(o, e)
	if err != nil || !strings.Contains(o, "Added webhook slack-ops") {
		t.Fatalf("add: %q %v", o, err)
	}
	t.Setenv("PAGER_URL", "https://127.0.0.1:1/hook/PAGERSECRET")
	if o, e, err = run(t, "alert", "webhook", "add", "pager", "--kind", "generic", "--from-env", "PAGER_URL", "--allow-private"); err != nil {
		t.Fatal(err)
	} else {
		collect(o, e)
	}
	o, e, err = run(t, "alert", "webhook", "list")
	collect(o, e)
	if err != nil || !strings.Contains(o, "slack-ops") || !strings.Contains(o, "pager") || !strings.Contains(o, "not used yet") {
		t.Fatalf("list: %q %v", o, err)
	}
	jo, _, _ := run(t, "--json", "alert", "webhook", "list")
	var infos []app.WebhookInfo
	if json.Unmarshal([]byte(jo), &infos) != nil || len(infos) != 2 {
		t.Fatalf("%s", jo)
	}
	collect(jo, "")

	// test
	if o, e, err = run(t, "alert", "webhook", "test", "slack-ops"); err != nil || !strings.Contains(o, "Sent a test message") {
		t.Fatalf("test: %q %q %v", o, e, err)
	}
	mu.Lock()
	if len(bodies) != 1 || !strings.Contains(bodies[0], "agentctl test alert") {
		t.Fatalf("webhook got %v", bodies)
	}
	mu.Unlock()
	if _, _, err = run(t, "alert", "webhook", "test", "nope"); err == nil {
		t.Fatal("test of a missing webhook")
	}
	if _, e, err = run(t, "alert", "webhook", "test", "pager"); err == nil {
		t.Fatal("the test against a closed port must fail")
	} else {
		collect(err.Error(), e)
	}

	// defaults
	o, _, err = run(t, "alert", "defaults", "--alert", "chat,slack-ops", "--remind", "12h")
	if err != nil || !strings.Contains(o, "chat + webhook slack-ops") || !strings.Contains(o, "12h") {
		t.Fatalf("defaults: %q %v", o, err)
	}
	for _, bad := range [][]string{{"--alert", "chat,nosuch"}, {"--warning", ""}, {"--remind", "soon"}, {"--ok", "A B"}} {
		if _, _, err := run(t, append([]string{"alert", "defaults"}, bad...)...); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}

	// per agent
	o, _, err = run(t, "agent", "alerts", "mon")
	if err != nil || !strings.Contains(o, "no rules of its own") || !strings.Contains(o, "(defaults)") {
		t.Fatalf("show: %q %v", o, err)
	}
	if _, _, err = run(t, "agent", "alerts", "mon", "--warning", "chat,pager", "--ok", "chat", "--remind", "0"); err != nil {
		t.Fatal(err)
	}
	o, _, _ = run(t, "agent", "alerts", "mon")
	if !strings.Contains(o, "warning  chat + webhook pager  (agent)") || !strings.Contains(o, "remind   off") || !strings.Contains(o, "alert    chat + webhook slack-ops  (defaults)") {
		t.Fatalf("rules: %q", o)
	}
	if _, _, err = run(t, "agent", "alerts", "mon", "--warning", "inherit"); err != nil {
		t.Fatal(err)
	}
	if st := mustState(t); st.Agents[0].Managed.Alerts.Warning != nil {
		t.Fatal("inherit did not clear the rule")
	}
	if o, _, err = run(t, "agent", "alerts", "mon", "--ack"); err != nil || !strings.Contains(o, "seen") {
		t.Fatalf("ack: %q %v", o, err)
	}
	o, _, _ = run(t, "agent", "show", "mon")
	if !strings.Contains(o, "Alerts     alert: chat + webhook slack-ops; warning: chat; ok: chat; remind off") {
		t.Fatalf("agent show:\n%s", o)
	}
	jo, _, _ = run(t, "--json", "agent", "show", "mon")
	if !strings.Contains(jo, `"alerts"`) {
		t.Fatalf("no alerts in show --json")
	}
	collect(o, jo)

	// removing a webhook that is used asks first (--yes is given by run(), so use no terminal: refused)
	var out, errb bytes.Buffer
	root := NewRoot()
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs([]string{"alert", "webhook", "remove", "slack-ops"})
	err = root.Execute()
	if err == nil || !strings.Contains(err.Error(), "confirmation needed") {
		t.Fatalf("remove without --yes: %v", err)
	}
	if l, _, _ := run(t, "--json", "alert", "webhook", "list"); !strings.Contains(l, "slack-ops") {
		t.Fatal("removed without asking")
	}
	if o, _, err = run(t, "alert", "webhook", "remove", "slack-ops"); err != nil || !strings.Contains(o, "Removed webhook slack-ops") {
		t.Fatalf("remove: %q %v", o, err)
	}
	if _, _, err = run(t, "alert", "webhook", "remove", "slack-ops"); err == nil {
		t.Fatal("second remove succeeded")
	}
	// the secret commands do not see the URL
	if o, _, _ = run(t, "secret", "list"); strings.Contains(o, "webhook") {
		t.Fatalf("secret list: %q", o)
	}
	if _, _, err = runStdin(t, "x", "secret", "set", "webhook/pager"); err == nil {
		t.Fatal("secret set took a webhook name")
	}

	// the URL is in none of the output of any command above, nor in the audit log, nor in agentctl.yaml
	st := mustState(t)
	b, _ := json.Marshal(st.Audit)
	all = append(all, string(b))
	a, _ := app.Open(context.Background())
	cfg, _ := os.ReadFile(filepath.Join(a.WS.Dir, "agentctl.yaml"))
	all = append(all, string(cfg))
	for _, s := range all {
		for _, needle := range []string{"CLISECRETXYZ", "PAGERSECRET", strings.TrimPrefix(srv.URL, "https://")} {
			if strings.Contains(s, needle) {
				t.Errorf("found %q in output: %.200s", needle, s)
			}
		}
	}
}

func TestAlertsCommandRefusesAgentsThatAreNotManaged(t *testing.T) {
	setup(t)
	if _, _, err := run(t, "agent", "create", "plain", "--kind", "custom", "--runtime", "none"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "agent", "alerts", "plain"); err == nil {
		t.Fatal("alerts for an agent that is not managed")
	}
	if _, _, err := run(t, "agent", "alerts", "plain", "--alert", "chat"); err == nil {
		t.Fatal("set alerts for an agent that is not managed")
	}
}
