package module

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// echoPlugin copies the example plugin into a temp dir and returns the dir.
func echoPlugin(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("example plugin is a python script")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	src, err := filepath.Abs("../../examples/modules/agentctl-module-echo")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "agentctl-module-echo"), data, 0o755); err != nil {
		t.Fatal(err)
	}
	// Not executable, must be ignored by Discover.
	if err := os.WriteFile(filepath.Join(dir, "agentctl-module-noexec"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDiscoverDirAndPath(t *testing.T) {
	dir := echoPlugin(t)
	origPath := os.Getenv("PATH")
	t.Setenv("PATH", "/nonexistent")
	found := Discover(dir)
	if len(found) != 1 || found[0].Info().Name != "echo" {
		t.Fatalf("Discover(dir) = %v", found)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+origPath)
	found = Discover()
	if len(found) != 1 || found[0].Info().Name != "echo" {
		t.Fatalf("Discover via PATH = %v", found)
	}
	in := found[0].Info()
	if !in.External || in.Path == "" || len(in.RoleSpec) != 1 || in.RoleSpec[0].Name != "scopes" {
		t.Fatalf("info = %+v", in)
	}
}

func TestExternalAllMethods(t *testing.T) {
	dir := echoPlugin(t)
	e := NewExternal("echo", filepath.Join(dir, "agentctl-module-echo"))
	env := &Env{Config: map[string]any{}, CacheDir: t.TempDir()}

	if err := e.ValidateRole(env, map[string]any{"scopes": []any{"echo:read"}}); err != nil {
		t.Fatalf("validate good spec: %v", err)
	}
	err := e.ValidateRole(env, map[string]any{"scopes": []any{"nope"}})
	if err == nil || !strings.Contains(err.Error(), "unknown scopes") {
		t.Fatalf("validate bad spec: %v", err)
	}

	perms, err := e.Catalog(env, "channel")
	if err != nil || len(perms) != 2 {
		t.Fatalf("catalog = %v, %v", perms, err)
	}

	tg := Target{
		Agent: &model.Agent{ID: "ag_1", Name: "a"},
		Role:  &model.Role{ID: "ro_1", Name: "r", Module: "echo", Spec: map[string]any{"scopes": []any{"echo:read", "channels:list"}}},
	}
	ch, state, err := e.Bind(env, tg, true)
	if err != nil || len(ch) != 1 || ch[0].Op != "create" || state["token_id"] == "" {
		t.Fatalf("bind dry-run = %v %v %v", ch, state, err)
	}
	tg.State = state
	ch, _, err = e.Bind(env, tg, false)
	if err != nil || ch[0].Op != "noop" {
		t.Fatalf("re-bind should be noop: %v %v", ch, err)
	}
	cr, err := e.Credentials(env, tg)
	if err != nil || cr.Env["ECHO_TOKEN"] == "" || cr.Files["echo-token"] == "" {
		t.Fatalf("credentials = %+v %v", cr, err)
	}
	eff, err := e.Effective(env, tg)
	if err != nil || len(eff) != 2 || !strings.HasPrefix(eff[0], "echo:read") {
		t.Fatalf("effective = %v %v", eff, err)
	}
	ch, err = e.Unbind(env, tg, false)
	if err != nil || ch[0].Op != "delete" {
		t.Fatalf("unbind = %v %v", ch, err)
	}
	// Error path: credentials without state.
	tg.State = nil
	if _, err := e.Credentials(env, tg); err == nil || !strings.Contains(err.Error(), "not bound") {
		t.Fatalf("credentials without state: %v", err)
	}
}

// noShellOnWindows skips tests whose fake plugin is a #!/bin/sh script.
func noShellOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake plugin is a shell script")
	}
}

func TestDiscoverWindowsNeedsExe(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	dir := t.TempDir()
	for _, n := range []string{"agentctl-module-win.exe", "agentctl-module-script", "agentctl-module-batch.bat"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", "")
	found := Discover(dir)
	if len(found) != 1 || found[0].Name() != "win" {
		t.Fatalf("Discover = %v", found)
	}
}

func TestExternalSecretsPassed(t *testing.T) {
	noShellOnWindows(t)
	dir := t.TempDir()
	// A plugin that echoes back the secrets it received as effective items.
	script := "#!/bin/sh\ncat > /dev/null\necho '{\"effective\":[\"ok\"]}'\n"
	p := filepath.Join(dir, "agentctl-module-s")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e := NewExternal("s", p)
	env := &Env{Config: map[string]any{"secrets": []any{"missing"}}, Secret: func(n string) (string, error) {
		return "", os.ErrNotExist
	}}
	if _, err := e.Effective(env, Target{Agent: &model.Agent{}, Role: &model.Role{}}); err == nil {
		t.Fatal("expected missing secret error")
	}
}

func TestExternalBadJSON(t *testing.T) {
	noShellOnWindows(t)
	dir := t.TempDir()
	p := filepath.Join(dir, "agentctl-module-bad")
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho not json\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := NewExternal("bad", p).Catalog(&Env{}, "")
	if err == nil || !strings.Contains(err.Error(), "bad JSON") {
		t.Fatalf("err = %v", err)
	}
}

// capPlugin writes a shell plugin that appends every method it is called with
// to <dir>/calls and answers from the case body.
func capPlugin(t *testing.T, caps string, cases string) (*External, string) {
	t.Helper()
	noShellOnWindows(t)
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	script := "#!/bin/sh\ncat > /dev/null\necho \"$1\" >> " + calls + "\ncase \"$1\" in\n" +
		"info) echo '{\"info\":{\"name\":\"cap\",\"capabilities\":" + caps + "}}';;\n" + cases + "\n*) echo '{}';;\nesac\n"
	p := filepath.Join(dir, "agentctl-module-cap")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return NewExternal("cap", p), calls
}

func TestPermissionIDsReportsPluginError(t *testing.T) {
	e, _ := capPlugin(t, `["permissions"]`, `permissions) echo '{"error":"boom"}';;`)
	if _, ok, err := PermissionIDs(e, nil); !ok || err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	e, _ = capPlugin(t, `["permissions"]`, `permissions) echo '{"ids":["a","b"]}';;`)
	if ids, ok, err := PermissionIDs(e, nil); !ok || err != nil || len(ids) != 2 {
		t.Fatalf("ids=%v ok=%v err=%v", ids, ok, err)
	}
	e, _ = capPlugin(t, `[]`, "")
	if _, ok, _ := PermissionIDs(e, nil); ok {
		t.Fatal("ok without capability")
	}
}

func TestAsHelpersWithoutCapabilities(t *testing.T) {
	e, calls := capPlugin(t, `[]`, "")
	var m Module = e
	if _, ok := AsChecker(m); ok {
		t.Error("AsChecker true")
	}
	if _, ok := AsPermissionRefs(m); ok {
		t.Error("AsPermissionRefs true")
	}
	if _, ok := AsPermissionEditor(m); ok {
		t.Error("AsPermissionEditor true")
	}
	if _, ok := AsUsageReporter(m); ok {
		t.Error("AsUsageReporter true")
	}
	if _, ok := m.(Checker); ok {
		t.Error("*External must not implement Checker itself")
	}
	data, _ := os.ReadFile(calls)
	if strings.TrimSpace(string(data)) != "info" {
		t.Fatalf("methods called = %q, want only info", data)
	}
}

func TestUnknownCapabilitiesIgnored(t *testing.T) {
	e, _ := capPlugin(t, `["telepathy"]`, "")
	if _, ok := AsChecker(e); ok || !e.HasCapability("telepathy") || e.HasCapability("check") {
		t.Fatal("capability lookup wrong")
	}
}

func TestAdaptersRoundTrip(t *testing.T) {
	cases := `check) echo '{"detail":"all good"}';;
permissions) echo '{"ids":["a","b"]}';;
add_permissions|remove_permissions) echo '{"spec":{"perms":["x"]}}';;
usage) echo '{"usage":{"items":[{"permission":"a","used":true},{"permission":"b","used":false}],"note":"n"}}';;`
	e, _ := capPlugin(t, `["check","permissions","edit","usage"]`, cases)
	env := &Env{Config: map[string]any{}}

	c, ok := AsChecker(e)
	if !ok {
		t.Fatal("no checker")
	}
	if d, err := c.Check(env); err != nil || d != "all good" {
		t.Fatalf("check = %q, %v", d, err)
	}
	refs, ok := AsPermissionRefs(e)
	if !ok {
		t.Fatal("no refs")
	}
	if ids := refs.RolePermissions(map[string]any{}); strings.Join(ids, ",") != "a,b" {
		t.Fatalf("ids = %v", ids)
	}
	ed, ok := AsPermissionEditor(e)
	if !ok {
		t.Fatal("no editor")
	}
	in := map[string]any{"perms": []any{"y"}}
	for _, f := range []func(map[string]any, []string) (map[string]any, error){ed.AddPermissions, ed.RemovePermissions} {
		out, err := f(in, []string{"x"})
		if err != nil || len(StrList(out, "perms")) != 1 || StrList(out, "perms")[0] != "x" {
			t.Fatalf("edit = %v, %v", out, err)
		}
	}
	if StrList(in, "perms")[0] != "y" {
		t.Fatal("input spec was changed")
	}
	ur, ok := AsUsageReporter(e)
	if !ok {
		t.Fatal("no usage reporter")
	}
	u, err := ur.Usage(env, Target{Agent: &model.Agent{}, Role: &model.Role{}})
	if err != nil || u.Note != "n" || len(u.Items) != 2 || !u.Items[0].Used || u.Items[1].Used {
		t.Fatalf("usage = %+v, %v", u, err)
	}
}

func TestAdapterErrors(t *testing.T) {
	cases := `check|permissions|usage) echo '{"error":"boom"}';;
add_permissions) echo '{"error":"x is not in this role"}';;
remove_permissions) echo '{}';;`
	e, _ := capPlugin(t, `["check","permissions","edit","usage"]`, cases)
	c, _ := AsChecker(e)
	if _, err := c.Check(&Env{}); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("check err = %v", err)
	}
	refs, _ := AsPermissionRefs(e)
	if ids := refs.RolePermissions(nil); ids != nil {
		t.Fatalf("ids on error = %v", ids)
	}
	ed, _ := AsPermissionEditor(e)
	if _, err := ed.AddPermissions(map[string]any{}, []string{"x"}); err == nil || !strings.Contains(err.Error(), "not in this role") {
		t.Fatalf("add err = %v", err)
	}
	if _, err := ed.RemovePermissions(map[string]any{}, []string{"x"}); err == nil || !strings.Contains(err.Error(), "returned no spec") {
		t.Fatalf("remove err = %v", err)
	}
	ur, _ := AsUsageReporter(e)
	if _, err := ur.Usage(&Env{}, Target{}); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("usage err = %v", err)
	}
}

func TestUsageNilIsError(t *testing.T) {
	e, _ := capPlugin(t, `["usage"]`, "")
	ur, _ := AsUsageReporter(e)
	if _, err := ur.Usage(&Env{}, Target{}); err == nil || !strings.Contains(err.Error(), "no usage") {
		t.Fatalf("err = %v", err)
	}
}

func TestEchoExampleCapabilities(t *testing.T) {
	dir := echoPlugin(t)
	e := NewExternal("echo", filepath.Join(dir, "agentctl-module-echo"))
	c, ok := AsChecker(e)
	if !ok {
		t.Fatal("echo declares check")
	}
	if d, err := c.Check(&Env{Config: map[string]any{"endpoint": "http://e"}}); err != nil || d != "echo endpoint http://e" {
		t.Fatalf("check = %q, %v", d, err)
	}
	ed, _ := AsPermissionEditor(e)
	spec := map[string]any{"scopes": []any{"echo:read"}}
	out, err := ed.AddPermissions(spec, []string{"echo:read", "echo:write"})
	if err != nil || strings.Join(StrList(out, "scopes"), ",") != "echo:read,echo:write" {
		t.Fatalf("add = %v, %v", out, err)
	}
	if _, err := ed.RemovePermissions(spec, []string{"echo:admin"}); err == nil || !strings.Contains(err.Error(), "echo:admin") {
		t.Fatalf("remove absent: %v", err)
	}
	ur, _ := AsUsageReporter(e)
	u, err := ur.Usage(&Env{}, Target{Agent: &model.Agent{}, Role: &model.Role{Spec: map[string]any{"scopes": []any{"echo:read", "channels:list"}}}})
	if err != nil || len(u.Items) != 2 || !u.Items[0].Used || u.Items[0].LastUsed == nil || u.Items[1].Used {
		t.Fatalf("usage = %+v, %v", u, err)
	}
}

func TestInfoTimesOut(t *testing.T) {
	noShellOnWindows(t)
	old := infoTimeout
	infoTimeout = 300 * time.Millisecond
	defer func() { infoTimeout = old }()
	p := filepath.Join(t.TempDir(), "agentctl-module-hang")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := NewExternal("hang", p)
	start := time.Now()
	info := e.Info()
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("info took %s", d)
	}
	if e.InfoErr() == nil || !strings.Contains(info.Description, "info failed") {
		t.Fatalf("info = %+v, err = %v", info, e.InfoErr())
	}
}
