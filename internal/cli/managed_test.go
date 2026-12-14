package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

func runIn(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	root := NewRoot()
	root.SetIn(strings.NewReader(stdin))
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(append([]string{"--yes"}, args...))
	err := root.Execute()
	return out.String(), errb.String(), err
}

func TestProviderKeyStorage(t *testing.T) {
	setup(t)
	const key = "sk-test-ABCDEFGHIJKLMNOP1234"
	if out, _, err := runIn(t, key+"\n", "provider", "set", "openai"); err != nil || strings.Contains(out, key) {
		t.Fatalf("set: %q %v", out, err)
	}
	t.Setenv("MY_KEY", "sk-or-from-env-0987654321zz")
	if out, _, err := runIn(t, "", "provider", "set", "openrouter", "--from-env", "MY_KEY"); err != nil || strings.Contains(out, "from-env") {
		t.Fatalf("from-env: %q %v", out, err)
	}
	for _, args := range [][]string{{"provider", "list"}, {"--json", "provider", "list"}, {"audit"}, {"secret", "list"}} {
		out, errs, err := runIn(t, "", args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if strings.Contains(out+errs, key) || strings.Contains(out+errs, "from-env-0987") {
			t.Fatalf("%v printed a key:\n%s", args, out)
		}
	}
	out, _, _ := runIn(t, "", "provider", "list")
	if !strings.Contains(out, "openai") || !strings.Contains(out, "set 20") || !strings.Contains(out, "not set") || strings.Contains(out, "1234") || strings.Contains(out, "ABCD") {
		t.Fatalf("list:\n%s", out)
	}
	var rows []struct {
		Name string
		Set  bool
	}
	jo, _, _ := runIn(t, "", "--json", "provider", "list")
	if err := json.Unmarshal([]byte(jo), &rows); err != nil || len(rows) != 3 || !rows[1].Set || rows[0].Set {
		t.Fatalf("json: %s %v", jo, err)
	}
	// stored under the namespaced name, rotation is audited, removal works
	if _, _, err := runIn(t, "sk-second-key-1234567890\n", "provider", "set", "openai"); err != nil {
		t.Fatal(err)
	}
	a, _ := app.Open(t.Context())
	st, _ := a.Load()
	if st.Secrets["provider/openai"] != "sk-second-key-1234567890" {
		t.Fatal("not stored under provider/openai")
	}
	var actions []string
	for _, e := range st.Audit {
		actions = append(actions, e.Action)
		if strings.Contains(e.Detail+e.Target, "sk-") {
			t.Fatalf("audit entry has a key: %+v", e)
		}
	}
	if !strings.Contains(strings.Join(actions, " "), "provider.rotate") {
		t.Fatalf("audit: %v", actions)
	}
	if _, _, err := runIn(t, "", "provider", "remove", "openai"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runIn(t, "", "provider", "remove", "openai"); err == nil {
		t.Fatal("removing twice succeeded")
	}
	if _, _, err := runIn(t, "k\n", "secret", "set", "provider/openai"); err == nil || !strings.Contains(err.Error(), "agentctl provider set openai") {
		t.Fatalf("secret set provider/...: %v", err)
	}
	for _, bad := range [][]string{{"provider", "set", "acme"}, {"provider", "set", "openai", "--from-env", "NOPE_UNSET"}} {
		if _, _, err := runIn(t, "k\n", bad...); err == nil {
			t.Fatalf("%v accepted", bad)
		}
	}
	if _, _, err := runIn(t, "two words\n", "provider", "set", "openai"); err == nil {
		t.Fatal("a key with a space was accepted")
	}
	if _, _, err := runIn(t, " \n", "provider", "set", "openai"); err == nil {
		t.Fatal("an empty key was accepted")
	}
}

func fakeBinaries(t *testing.T) (supOut string) {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	dir := t.TempDir()
	supOut = filepath.Join(dir, "sup")
	exe := filepath.Join(dir, "agentctl")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\necho \"$@\" > '"+supOut+".args'\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := app.Executable
	app.Executable = func() (string, error) { return exe, nil }
	t.Cleanup(func() { app.Executable = old })
	bin := t.TempDir()
	_ = os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return supOut
}

func TestLaunchHappyPath(t *testing.T) {
	setup(t)
	sup := fakeBinaries(t)
	if _, _, err := run(t, "role", "create", "rd", "--module", "clifake", "--set", "perms=read"); err != nil {
		t.Fatal(err)
	}
	wd := t.TempDir()
	out, errs, err := run(t, "launch", "scout", "--kind", "claude-code", "--role", "rd", "--access", "read", "--model", "opus", "--task", "look around", "--workdir", wd)
	if err != nil {
		t.Fatalf("launch: %v\n%s", err, errs)
	}
	defer run(t, "agent", "stop", "scout")
	if !strings.Contains(out, "agentctl chat scout") || !strings.Contains(errs, "Bound scout to rd") {
		t.Fatalf("out:\n%s\nerr:\n%s", out, errs)
	}
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(sup + ".args"); err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	b, _ := os.ReadFile(sup + ".args")
	if !strings.HasPrefix(string(b), "agent-run ag_") {
		t.Fatalf("supervisor argv %q", b)
	}
	show, _, _ := run(t, "agent", "show", "scout")
	if !strings.Contains(show, "Managed") || !strings.Contains(show, "access read") || !strings.Contains(show, "model opus") || !strings.Contains(show, "look around") || !strings.Contains(show, "running") {
		t.Fatalf("show:\n%s", show)
	}
	js, _, _ := run(t, "--json", "agent", "show", "scout")
	if !strings.Contains(js, `"managed"`) || !strings.Contains(js, `"access": "read"`) {
		t.Fatalf("json show lacks the spec:\n%s", js)
	}
	if st := mustState(t); len(st.BindingsForAgent(st.Agents[0].ID)) != 1 || st.Agents[0].Runtime.Workdir != wd {
		t.Fatal("role not bound or workdir lost")
	}
}

func mustState(t *testing.T) *model.State {
	t.Helper()
	a, err := app.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	st, err := a.Load()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestLaunchFailures(t *testing.T) {
	setup(t)
	fakeBinaries(t)
	if _, _, err := run(t, "role", "create", "rd", "--module", "clifake", "--set", "perms=read"); err != nil {
		t.Fatal(err)
	}
	// Checked before anything is created: nothing is left behind.
	for name, args := range map[string][]string{
		"unknown role":   {"launch", "a1", "--kind", "claude-code", "--role", "nope"},
		"bad kind":       {"launch", "a2", "--kind", "custom"},
		"byok no key":    {"launch", "a3", "--kind", "byok", "--provider", "openai", "--model", "m"},
		"no codex":       {"launch", "a4", "--kind", "codex"},
		"bad access":     {"launch", "a5", "--kind", "claude-code", "--access", "root"},
		"byok no model":  {"launch", "a6", "--kind", "byok", "--provider", "openai"},
		"missing folder": {"launch", "a7", "--kind", "claude-code", "--workdir", "/nonexistent/x"},
	} {
		if _, _, err := run(t, args...); err == nil {
			t.Errorf("%s: succeeded", name)
		}
	}
	if st := mustState(t); len(st.Agents) != 0 {
		t.Fatalf("a failed pre-check left %d agent(s)", len(st.Agents))
	}
	// A failure after create keeps the agent and says what to do next.
	cliFakePlanErr = os.ErrPermission
	defer func() { cliFakePlanErr = nil }()
	_, _, err := run(t, "launch", "half", "--kind", "claude-code", "--role", "rd")
	if err == nil {
		t.Fatal("launch with a failing bind succeeded")
	}
	for _, want := range []string{"Created agent half", "not deleted", "agentctl bind half rd", "agentctl agent start half"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
	if st := mustState(t); len(st.Agents) != 1 || st.Agents[0].Name != "half" || len(st.Bindings) != 0 {
		t.Fatal("agent was not kept as created")
	}
	// A start failure after a successful bind.
	cliFakePlanErr = nil
	t.Setenv("PATH", t.TempDir()+string(os.PathListSeparator)+"/nonexistent")
	if _, _, err := run(t, "launch", "x", "--kind", "claude-code"); err == nil || !strings.Contains(err.Error(), "claude is not installed") {
		t.Fatalf("missing claude: %v", err)
	}
}

func TestCreateManagedFlags(t *testing.T) {
	setup(t)
	if _, _, err := run(t, "agent", "create", "c1", "--kind", "codex", "--access", "full", "--arg", "--foo", "--arg", "bar"); err != nil {
		t.Fatal(err)
	}
	st := mustState(t)
	m := st.Agents[0].Managed
	if m == nil || m.Access != "full" || strings.Join(m.ExtraArgs, ",") != "--foo,bar" {
		t.Fatalf("managed = %+v", m)
	}
	// a plain claude-code agent with its own command stays an ordinary agent
	if _, _, err := run(t, "agent", "create", "c2", "--kind", "claude-code", "--", "claude", "-p"); err != nil {
		t.Fatal(err)
	}
	if st := mustState(t); st.Agents[1].Managed != nil {
		t.Fatal("legacy claude-code agent became managed")
	}
	// codex and byok with a command and no managed flag are plain agents, like claude-code
	for _, kind := range []string{"codex", "byok"} {
		if _, _, err := run(t, "agent", "create", "p-"+kind, "--kind", kind, "--runtime", "local", "--", "sleep", "5"); err != nil {
			t.Fatalf("%s with a command: %v", kind, err)
		}
		if _, _, err := run(t, "agent", "create", "q-"+kind, "--kind", kind, "--cmd", "sleep,5"); err != nil {
			t.Fatalf("%s with --cmd: %v", kind, err)
		}
	}
	for _, ag := range mustState(t).Agents[2:] {
		if ag.Managed != nil || len(ag.Runtime.Command) == 0 {
			t.Fatalf("%s: managed=%v cmd=%v", ag.Name, ag.Managed, ag.Runtime.Command)
		}
	}
	// --arg that can undo the access level is warned about
	_, errs, err := run(t, "agent", "create", "w1", "--kind", "codex", "--arg", "--sandbox=danger-full-access")
	if err != nil || !strings.Contains(errs, "can override the access level") {
		t.Fatalf("no warning: %q %v", errs, err)
	}
	for _, args := range [][]string{
		{"agent", "create", "c3", "--kind", "claude-code", "--task", "x", "--", "claude"},
		{"agent", "create", "c4", "--kind", "codex", "--runtime", "docker"},
		{"agent", "create", "c5", "--kind", "custom", "--task", "x"},
	} {
		if _, _, err := run(t, args...); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}

func TestAgentRunNeedsSupervisorEnv(t *testing.T) {
	t.Setenv("AGENTCTL_AGENT_DIR", "")
	t.Setenv("AGENTCTL_CONTROL_URL", "")
	if _, _, err := run(t, "agent-run", "ag_1"); err == nil {
		t.Fatal("agent-run ran outside a supervised start")
	}
	// hidden from help
	out, _, _ := run(t, "--help")
	if strings.Contains(out, "agent-run") {
		t.Fatal("agent-run is not hidden")
	}
}

func TestDoctorReportsManagedTools(t *testing.T) {
	setup(t)
	fakeBinaries(t)
	_, _, _ = runIn(t, "sk-doctor-test-key-1234\n", "provider", "set", "anthropic")
	out, _, _ := run(t, "doctor")
	if !strings.Contains(out, "managed claude") || !strings.Contains(out, "managed codex") || !strings.Contains(out, "provider keys") || strings.Contains(out, "sk-doctor") {
		t.Fatalf("doctor:\n%s", out)
	}
	if !strings.Contains(out, "keys set: anthropic") {
		t.Fatalf("doctor:\n%s", out)
	}
}

// The launch errors name flags, as they did before the logic moved to app.
func TestLaunchErrorWordingNamesFlags(t *testing.T) {
	setup(t)
	fakeBinaries(t)
	for want, args := range map[string][]string{
		"--kind must be claude-code, codex or byok":  {"launch", "a1", "--kind", "custom"},
		"--runtime must be local or docker":          {"launch", "a2", "--kind", "claude-code", "--runtime", "none"},
		"--workdir /nonexistent/x is not a folder":   {"launch", "a3", "--kind", "claude-code", "--workdir", "/nonexistent/x"},
		"--image only applies with --runtime docker": {"launch", "a4", "--kind", "claude-code", "--image", "img"},
	} {
		_, _, err := run(t, args...)
		if err == nil || err.Error() != want {
			t.Errorf("%v: error %v, want %q", args, err, want)
		}
	}
	// The kind is checked before the workspace is opened (so even outside one).
	t.Chdir(t.TempDir())
	t.Setenv("AGENTCTL_WORKSPACE", "")
	if _, _, err := run(t, "launch", "x", "--kind", "custom"); err == nil || err.Error() != "--kind must be claude-code, codex or byok" {
		t.Errorf("outside a workspace: %v", err)
	}
}
