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
