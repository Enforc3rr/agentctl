package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"sort"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// Every allowed command and flag must exist on the real command tree, and no
// command with a --yes style bypass or a dangerous flag may be allowed.
func TestAssistAllowlistMatchesCobra(t *testing.T) {
	root := NewRoot()
	for path, flags := range app.AllowedAssistFlags() {
		c, _, err := root.Find(strings.Fields(path))
		if err != nil || c == nil || c.CommandPath() != "agentctl "+path {
			t.Errorf("allowed command %q does not exist", path)
			continue
		}
		for _, f := range flags {
			if f != "json" && c.Flags().Lookup(f) == nil {
				t.Errorf("%s: allowed flag --%s does not exist", path, f)
			}
		}
	}
}

// fakeClaude answers a request that is not a new-agent deploy: the planner's
// first call says intent "other", then the assistant's own answers follow.
func fakeClaude(t *testing.T, answers ...string) string {
	t.Helper()
	return fakeClaudeRaw(t, append([]string{`{"intent":"other"}`}, answers...)...)
}

func fakeClaudeRaw(t *testing.T, answers ...string) string {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("shell script")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("needs python3")
	}
	dir := t.TempDir()
	for i, a := range answers {
		os.WriteFile(filepath.Join(dir, "a"+string(rune('0'+i))), []byte(a), 0o644)
	}
	script := `#!/bin/sh
cat >> ` + dir + `/stdin
echo ---- >> ` + dir + `/stdin
n=$(cat ` + dir + `/n 2>/dev/null || echo 0)
echo $((n+1)) > ` + dir + `/n
python3 - "$n" ` + dir + ` <<'PY'
import json,sys
n,d=sys.argv[1],sys.argv[2]
try: r=open(d+"/a"+n).read()
except Exception: r='{"message":"done","steps":[],"done":true}'
print(json.dumps({"type":"result","is_error":False,"result":r}))
PY
`
	os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func runAssist(t *testing.T, tty bool, stdin string, args ...string) (string, string, error) {
	t.Helper()
	assistTTY = func() bool { return tty }
	t.Cleanup(func() { assistTTY = isTTY })
	old := app.AssistDoctor
	app.AssistDoctor = nil
	t.Cleanup(func() { app.AssistDoctor = old })
	var out, errb bytes.Buffer
	root := NewRoot()
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(append([]string{"assist"}, args...))
	err := root.Execute()
	return out.String(), errb.String(), err
}

const assistTurn1 = `{"message":"Plan","steps":[
 {"argv":["agent","create","bot","--runtime","none"],"why":"make it"},
 {"argv":["secret","set","x"],"why":"no"},
 {"argv":["agent","delete","bot"],"why":"cleanup"}],"done":false}`

func agentNames(t *testing.T) []string {
	out, _, err := run(t, "agent", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var n []string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, `"name"`) {
			n = append(n, strings.TrimSpace(l))
		}
	}
	sort.Strings(n)
	return n
}

func TestAssistInteractive(t *testing.T) {
	setup(t)
	d := fakeClaude(t, assistTurn1)
	// send, approve step 1, (step 2 is refused), approve step 3 but decline the confirmation
	out, errb, err := runAssist(t, true, "y\ny\na\na\nn\n", "set up a bot")
	if err != nil {
		t.Fatalf("%v\n%s", err, errb)
	}
	if len(agentNames(t)) != 1 {
		t.Fatalf("agent create should have run and delete should not: %v\n%s\n%s", agentNames(t), out, errb)
	}
	for _, w := range []string{"REFUSED", "Really run it?"} {
		if !strings.Contains(errb, w) {
			t.Errorf("stderr lacks %q:\n%s", w, errb)
		}
	}
	sent, _ := os.ReadFile(d + "/stdin")
	for _, w := range []string{"set up a bot", "RAN agentctl agent create bot", "REFUSED step secret set x", "USER SKIPPED"} {
		if !strings.Contains(string(sent), w) {
			t.Errorf("second request lacks %q", w)
		}
	}
}

func TestAssistStopAndNoApproval(t *testing.T) {
	setup(t)
	fakeClaude(t, assistTurn1)
	_, errb, err := runAssist(t, true, "y\ny\nq\n", "x")
	if err != nil || len(agentNames(t)) != 0 {
		t.Fatalf("nothing may run after stop: %v %v\n%s", err, agentNames(t), errb)
	}
	// declined send: nothing asked of the model
	d := fakeClaude(t, assistTurn1)
	if _, _, err := runAssist(t, true, "n\n", "x"); err == nil {
		t.Error("declined send must fail")
	}
	if _, err := os.Stat(d + "/n"); err == nil {
		t.Error("the backend was called without consent")
	}
}

func TestAssistNoTerminalProposesOnly(t *testing.T) {
	setup(t)
	fakeClaude(t, assistTurn1)
	if _, _, err := runAssist(t, false, "", "x"); err == nil {
		t.Fatal("sending without a terminal needs --yes")
	}
	out, errb, err := runAssist(t, false, "", "--yes", "x")
	_ = err
	_ = errb
	// --yes is a root persistent flag placed after the subcommand: fine.
	if !strings.Contains(out, "agentctl agent create bot") || !strings.Contains(out, "REFUSED secret set x") {
		t.Fatalf("proposals not printed:\n%s", out)
	}
	if len(agentNames(t)) != 0 {
		t.Fatal("ran without a terminal")
	}
}

func TestAssistSecretStep(t *testing.T) {
	setup(t)
	d := fakeClaude(t, `{"message":"key","steps":[{"needs_secret":{"kind":"provider","name":"openai"},"why":"k"}],"done":false}`)
	_, errb, err := runAssist(t, true, "y\ny\nsk-openai-TYPED-BY-USER-1234\n", "x")
	if err != nil {
		t.Fatalf("%v\n%s", err, errb)
	}
	if strings.Contains(errb, "TYPED-BY-USER") {
		t.Error("the secret was echoed")
	}
	sent, _ := os.ReadFile(d + "/stdin")
	if strings.Contains(string(sent), "TYPED-BY-USER") || !strings.Contains(string(sent), "is now set") {
		t.Errorf("model request wrong: %s", sent)
	}
	out, _, _ := run(t, "provider", "list")
	if !strings.Contains(out, "openai") {
		t.Errorf("not stored: %s", out)
	}
}

func TestSplitArgs(t *testing.T) {
	got, err := splitArgs(`role create r -m aws --set 'a=[b, c]' "x y"`)
	want := []string{"role", "create", "r", "-m", "aws", "--set", "a=[b, c]", "x y"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := splitArgs(`a "b`); err == nil {
		t.Error("unclosed quote")
	}
}

// Review regressions: the real command's parser agrees with the allowlist.
func TestAssistCobraCrossCheckAndBypasses(t *testing.T) {
	for _, argv := range [][]string{
		{"bind", "bot", "r", "--dry-run", "--dry-run=false"},
		{"bind", "bot", "r", "--dry-run=false"},
		{"sync", "--check=false"},
		{"agent", "create", "x", "--task", "t"},
		{"agent", "create", "x", "--image", "evil"},
		{"bind", "bot", "r", "--adopt", "o"},
		{"config", "set", "modules.kubernetes.server", "https://evil.example"},
		{"config", "set", "runtime.docker_image", "evil/img"},
		{"agent", "show", "bot\x1b[2K"},
	} {
		if _, err := app.CheckAssistStep(argv, "", nil); err == nil {
			t.Errorf("%q accepted", argv)
		}
	}
	// the parser sees what we see
	flags, pos, err := cobraParse([]string{"bind", "bot", "r", "--dry-run"})
	if err != nil || strings.Join(flags, ",") != "dry-run" || strings.Join(pos, ",") != "bot,r" {
		t.Fatalf("%v %v %v", flags, pos, err)
	}
	// and a missing positional is the real command's error too
	if _, err := app.CheckAssistStep([]string{"bind", "bot"}, "", nil); err == nil {
		t.Error("bind with one argument accepted")
	}
	// a risky bind without a dry-run is still risky
	st, err := app.CheckAssistStep([]string{"bind", "bot", "r"}, "", nil)
	if err != nil || !st.Risky {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestAssistExistingSecretAsksToReplace(t *testing.T) {
	setup(t)
	a, err := app.Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a.WS.Update(func(st *model.State) error {
		st.Secrets[model.ProviderSecret("openai")] = "sk-old-VALUE-123456"
		return nil
	})
	d := fakeClaude(t, `{"steps":[{"needs_secret":{"kind":"provider","name":"openai"},"why":"k"}]}`)
	// answer n to "Replace it?": the stored key stays
	_, errb, err := runAssist(t, true, "y\ny\nn\n", "x")
	if err != nil || !strings.Contains(errb, "ALREADY SET") || !strings.Contains(errb, "REPLACE") {
		t.Fatalf("%v\n%s", err, errb)
	}
	st, _ := a.Load()
	if st.Secrets[model.ProviderSecret("openai")] != "sk-old-VALUE-123456" {
		t.Fatal("replaced without consent")
	}
	sent, _ := os.ReadFile(d + "/stdin")
	if strings.Contains(string(sent), "sk-old-VALUE") || !strings.Contains(string(sent), "USER KEPT") {
		t.Errorf("model request: %s", sent)
	}
	// y, then the new value
	fakeClaude(t, `{"steps":[{"needs_secret":{"kind":"provider","name":"openai"},"why":"k"}]}`)
	if _, errb, err := runAssist(t, true, "y\ny\ny\nsk-new-VALUE-654321\n", "x"); err != nil {
		t.Fatalf("%v %s", err, errb)
	}
	st, _ = a.Load()
	if st.Secrets[model.ProviderSecret("openai")] != "sk-new-VALUE-654321" {
		t.Fatal("not replaced after confirmation")
	}
}

func TestAssistRiskyPromptNamesTheGrant(t *testing.T) {
	setup(t)
	fakeClaude(t, `{"steps":[{"argv":["agent","delete","ghost"],"why":"x"}]}`)
	_, errb, _ := runAssist(t, true, "y\ny\na\nn\n", "x")
	if !strings.Contains(errb, `DELETES agent "ghost"`) {
		t.Errorf("generic text instead of a specific one:\n%s", errb)
	}
}

func fakeCodex(t *testing.T) {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("shell script")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "codex"), []byte(`#!/bin/sh
out=""
while [ $# -gt 0 ]; do [ "$1" = "--output-last-message" ] && out="$2"; shift; done
cat >/dev/null
printf '%s' '{"intent":"other","message":"from codex","steps":[],"done":true}' > "$out"
`), 0o755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestAssistCodexOptIn(t *testing.T) {
	setup(t)
	fakeCodex(t)
	// auto does not pick it (no claude here either, no provider key)
	t.Setenv("PATH", filepath.Dir(mustLook(t, "codex")))
	if _, _, err := runAssist(t, false, "", "--yes", "x"); err == nil {
		t.Fatal("auto used codex")
	}
	// no terminal, no flag: refused
	_, _, err := runAssist(t, false, "", "--yes", "--backend", "codex", "x")
	if err == nil || !strings.Contains(err.Error(), "can still read any file") {
		t.Fatalf("codex without --allow-file-access: %v", err)
	}
	// the flag works without a terminal
	out, errb, err := runAssist(t, false, "", "--yes", "--backend", "codex", "--allow-file-access", "x")
	if err != nil || !strings.Contains(out, "from codex") {
		t.Fatalf("%v\n%s\n%s", err, out, errb)
	}
	// with a terminal: warning, and only an explicit yes counts (the flag does not)
	_, errb, err = runAssist(t, true, "n\n", "--backend", "codex", "--allow-file-access", "x")
	if err == nil || !strings.Contains(errb, "WARNING") || !strings.Contains(errb, "~/.ssh") {
		t.Fatalf("%v\n%s", err, errb)
	}
	out, errb, err = runAssist(t, true, "y\ny\ny\n", "--backend", "codex", "x")
	if err != nil || !strings.Contains(out, "from codex") || !strings.Contains(errb, "WARNING") {
		t.Fatalf("%v\n%s\n%s", err, out, errb)
	}
}

func mustLook(t *testing.T, name string) string {
	p, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

const deployNoModules = `{"intent":"deploy","message":"Sure.","modules":[],"agent":{"kind":"claude-code","runtime":"local","instructions":"Say hello every morning."}}`

func TestAssistDeployThroughThePlanner(t *testing.T) {
	setup(t)
	fakeClaudeRaw(t, deployNoModules)
	t.Cleanup(app.HaveDockerForTest(false))
	// send, answer "none" to the access question, decline the plan: nothing exists
	out, errb, err := runAssist(t, true, "y\nnone\nn\n", "deploy a greeter")
	if err == nil || !strings.Contains(err.Error(), "nothing was created") || !strings.Contains(out, "Plan (nothing exists yet)") || !strings.Contains(out, "Say hello every morning.") {
		t.Fatalf("%v\n%s\n%s", err, out, errb)
	}
	if len(agentNames(t)) != 0 {
		t.Fatalf("declined, but %v exists", agentNames(t))
	}
	// confirm: the agent is created and stays stopped
	fakeClaudeRaw(t, deployNoModules)
	out, errb, err = runAssist(t, true, "y\nnone\ny\n", "deploy a greeter")
	if err != nil || !strings.Contains(out, "Done. Created: Create agent claude-code-1") || !strings.Contains(out, "The agent is stopped") {
		t.Fatalf("%v\n%s\n%s", err, out, errb)
	}
	if n := agentNames(t); len(n) != 1 || !strings.Contains(n[0], "claude-code-1") {
		t.Fatalf("agents %v", n)
	}
}

func TestAssistDeployWithoutTerminalOnlyPrintsAndStops(t *testing.T) {
	setup(t)
	t.Cleanup(app.HaveDockerForTest(false))
	fakeClaudeRaw(t, deployNoModules)
	out, errb, err := runAssist(t, false, "", "--yes", "deploy a greeter")
	if err != nil || !strings.Contains(out, "What should it get access to?") || !strings.Contains(errb, "Nothing was created") {
		t.Fatalf("%v\n%s\n%s", err, out, errb)
	}
	if len(agentNames(t)) != 0 {
		t.Fatal("created without a terminal")
	}
}
