package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
)

// installEcho copies the example plugin into the workspace and trusts it.
func installEcho(t *testing.T) {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("example plugin is a python script")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	setup(t)
	data, err := os.ReadFile("../../examples/modules/agentctl-module-echo")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(os.Getenv("AGENTCTL_WORKSPACE"), "modules")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agentctl-module-echo"), data, 0o755); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "module", "trust", "echo")
}

func TestPluginRoleAddRemoveAndCatalogCheck(t *testing.T) {
	installEcho(t)
	mustRun(t, "role", "create", "er", "-m", "echo", "--set", "scopes=[echo:read]")

	out, _, err := run(t, "role", "add", "er", "echo:write")
	if err != nil || !strings.Contains(out, "Added 1 permission(s) to er") {
		t.Fatalf("add: %q, %v", out, err)
	}
	out, _, _ = run(t, "role", "show", "er")
	if !strings.Contains(out, "- echo:read") || !strings.Contains(out, "- echo:write") {
		t.Fatalf("show: %s", out)
	}
	// The catalogue check goes through the plugin's `permissions`.
	_, _, err = run(t, "role", "add", "er", "echo:wirte")
	if err == nil || !strings.Contains(err.Error(), `unknown permission "echo:wirte" (did you mean echo:write?)`) {
		t.Fatalf("typo err = %v", err)
	}
	if _, _, err = run(t, "role", "remove", "er", "echo:write"); err != nil {
		t.Fatal(err)
	}
	_, _, err = run(t, "role", "remove", "er", "echo:write")
	if err == nil || !strings.Contains(err.Error(), "echo:write") {
		t.Fatalf("remove absent err = %v", err)
	}
}

func TestPluginDoctorShowsCheckDetail(t *testing.T) {
	installEcho(t)
	mustRun(t, "config", "set", "modules.echo.endpoint", "http://echo.test")
	rows, err := doctorRows(t)
	if err != nil {
		t.Fatal(err)
	}
	r := findRow(rows, "module echo")
	if r == nil || r.Status != docOK || r.Message != "echo endpoint http://echo.test" {
		t.Fatalf("row = %+v", r)
	}
}

func TestModuleInfoShowsCapabilities(t *testing.T) {
	installEcho(t)
	out, _, err := run(t, "module", "info", "echo")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Supports: doctor credential check, permission name check, role add/remove, unused") {
		t.Fatalf("plugin info: %s", out)
	}
	out, _, err = run(t, "module", "info", "cliplain")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Supports: core methods only\n") {
		t.Fatalf("cliplain info: %s", out)
	}
}

// installShellPlugin writes a shell-script plugin into the workspace and,
// if trust is set, trusts it. Each run appends its method to the returned
// log file.
func installShellPlugin(t *testing.T, name, body string, trust bool) string {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("plugin is a shell script")
	}
	ws := os.Getenv("AGENTCTL_WORKSPACE")
	log := filepath.Join(t.TempDir(), "calls")
	dir := filepath.Join(ws, "modules")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho \"$1\" >> " + log + "\ncat >/dev/null\ncase \"$1\" in\n" + body + "\n*) echo '{}' ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "agentctl-module-"+name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if trust {
		mustRun(t, "module", "trust", name)
	}
	return log
}

func callCount(t *testing.T, log, method string) int {
	t.Helper()
	data, _ := os.ReadFile(log)
	n := 0
	for _, l := range strings.Split(string(data), "\n") {
		if l == method {
			n++
		}
	}
	return n
}

func TestPluginNoOpWithNumbersAndInfoOnce(t *testing.T) {
	setup(t)
	// add_permissions hands back the spec unchanged: through JSON, 3 is a
	// float64 and the list is []any, which must still count as no change.
	log := installShellPlugin(t, "num", `info) echo '{"info":{"name":"num","capabilities":["edit"]}}' ;;
add_permissions) echo '{"spec":{"n":3,"scopes":["a"]}}' ;;`, true)
	mustRun(t, "role", "create", "nr", "-m", "num", "--set", "n=3", "--set", "scopes=[a]")
	before := callCount(t, log, "info")
	out, _, err := run(t, "role", "add", "nr", "a")
	if err != nil || !strings.Contains(out, "nr already has that: nothing changed") {
		t.Fatalf("add: %q, %v", out, err)
	}
	if n := callCount(t, log, "info") - before; n != 1 {
		t.Fatalf("info ran %d times in one role add, want 1", n)
	}
	audit, _, _ := run(t, "audit")
	if strings.Count(audit, "role.update") != 0 {
		t.Fatalf("no-op was audited: %s", audit)
	}
}

func TestPluginWithoutEditExplainsWhy(t *testing.T) {
	setup(t)
	installShellPlugin(t, "plain", `info) echo '{"info":{"name":"plain"}}' ;;`, true)
	mustRun(t, "role", "create", "pr", "-m", "plain", "--set", "x=1")
	_, _, err := run(t, "role", "add", "pr", "y")
	if err == nil || !strings.Contains(err.Error(), "does not support role add/remove") {
		t.Fatalf("plain err = %v", err)
	}

	installShellPlugin(t, "broken", `info) echo '{"error":"boom"}' ;;`, true)
	mustRun(t, "role", "create", "br", "-m", "broken", "--set", "x=1", "--no-check")
	_, _, err = run(t, "role", "add", "br", "y")
	if err == nil || !strings.Contains(err.Error(), "did not describe itself") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("broken err = %v", err)
	}

	log := installShellPlugin(t, "stranger", `info) echo '{"info":{"name":"stranger","capabilities":["edit"]}}' ;;`, false)
	out, _, _ := run(t, "module", "info", "stranger")
	if !strings.Contains(out, "Supports: unknown until trusted") {
		t.Fatalf("untrusted info: %s", out)
	}
	if data, _ := os.ReadFile(log); len(data) != 0 {
		t.Fatalf("untrusted plugin ran: %s", data)
	}
}
