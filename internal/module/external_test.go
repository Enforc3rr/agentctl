package module

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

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
