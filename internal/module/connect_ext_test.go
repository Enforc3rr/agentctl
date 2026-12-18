package module

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConnectorAdaptersOverTheProtocol(t *testing.T) {
	noShellOnWindows(t)
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	script := `#!/bin/sh
body=$(cat)
echo "$1 $body" >> ` + calls + `
case "$1" in
info) echo '{"info":{"name":"cap","capabilities":["connections"]}}';;
connections) echo '{"connection_field":"cluster","connections":[{"name":"a","label":"a  one","detail":"ctx a"}]}';;
discover) echo '{"step":{"title":"Connect","headers":["Context"],"candidates":[{"id":"c1","columns":["c1"],"consent":true}]}}';;
connect) echo '{"patch":{"key":"clusters","add":[{"name":"n","context":"c1"}],"checked":["n: ok"]}}';;
disconnect) echo '{"patch":{"key":"clusters","remove":["a"]}}';;
esac
`
	p := filepath.Join(dir, "agentctl-module-cap")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e := NewExternal("cap", p)
	c, ok := AsConnector(e)
	if !ok {
		t.Fatal("no Connector with the capability")
	}
	env := &Env{Config: map[string]any{"secrets": []any{"tok"}}, Secret: func(string) (string, error) { return "SUPERSECRETVALUE", nil }, Connection: "a"}
	conns, err := c.Connections(env)
	if err != nil || len(conns) != 1 || conns[0].Name != "a" || conns[0].Detail != "ctx a" {
		t.Fatalf("connections %+v %v", conns, err)
	}
	if f := c.ConnectionField(); f != "cluster" {
		t.Fatalf("field %q", f)
	}
	st, err := c.Discover(env)
	if err != nil || st.Title != "Connect" || !st.Candidates[0].Consent {
		t.Fatalf("step %+v %v", st, err)
	}
	patch, err := c.Connect(env, map[string]string{"c1": "n"}, nil, []string{"c1"})
	if err != nil || patch.Key != "clusters" || Str(patch.Add[0], "name") != "n" || patch.Checked[0] != "n: ok" {
		t.Fatalf("patch %+v %v", patch, err)
	}
	patch, err = c.Disconnect(env, "a")
	if err != nil || len(patch.Remove) != 1 || patch.Remove[0] != "a" {
		t.Fatalf("disconnect %+v %v", patch, err)
	}
	if caps := Capabilities(e); len(caps) != 1 || caps[0] != CapConnections {
		t.Fatalf("caps %v", caps)
	}
	b, _ := os.ReadFile(calls)
	log := string(b)
	if strings.Contains(log, "SUPERSECRETVALUE") {
		t.Fatalf("a secret reached the plugin:\n%s", log)
	}
	if !strings.Contains(log, `"picks":{"c1":"n"}`) || !strings.Contains(log, `"consent":["c1"]`) || !strings.Contains(log, `"name":"a"`) {
		t.Fatalf("connect arguments not sent:\n%s", log)
	}

	// without the capability the plugin is never asked
	e2, calls2 := capPlugin(t, `[]`, "")
	if _, ok := AsConnector(e2); ok {
		t.Fatal("Connector without the capability")
	}
	if b, _ := os.ReadFile(calls2); strings.Contains(string(b), "connections") {
		t.Fatalf("plugin was called: %s", b)
	}
	// an empty answer is an error, not a nil dereference
	e3, _ := capPlugin(t, `["connections"]`, "")
	c3, _ := AsConnector(e3)
	if _, err := c3.Discover(nil); err == nil {
		t.Fatal("empty step accepted")
	}
	if _, err := c3.Connect(nil, nil, nil, nil); err == nil {
		t.Fatal("empty patch accepted")
	}
	if _, err := c3.Disconnect(nil, "x"); err == nil {
		t.Fatal("empty patch accepted")
	}
}

func TestConnectorPluginOutputIsCapped(t *testing.T) {
	e, _ := capPlugin(t, `["connections"]`, `discover) head -c 2000000 /dev/zero | tr '\0' 'x';;`)
	c, _ := AsConnector(e)
	if _, err := c.Discover(nil); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("err %v", err)
	}
}

func TestConsentIDsAndError(t *testing.T) {
	st := &ConnectStep{Candidates: []ConnectCandidate{{ID: "b", Consent: true}, {ID: "a"}, {ID: "c", Consent: true}}}
	if got := strings.Join(ConsentIDs(st), ","); got != "b,c" {
		t.Fatalf("ids %s", got)
	}
	var err error = &ConsentError{ID: "x", Reason: "needs yes"}
	var ce *ConsentError
	if !errors.As(err, &ce) || ce.Error() != "needs yes" {
		t.Fatal("ConsentError")
	}
}
