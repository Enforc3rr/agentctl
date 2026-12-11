package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// cliCheck is a module with a Check whose result tests control.
type cliCheck struct{ cliFake }

var cliCheckErr error

func init() { module.Register(cliCheck{}) }

func (cliCheck) Info() module.Info { return module.Info{Name: "clicheck"} }
func (cliCheck) Check(*module.Env) (string, error) {
	if cliCheckErr != nil {
		return "", cliCheckErr
	}
	return "account 123", nil
}

func doctorRows(t *testing.T, args ...string) ([]checkResult, error) {
	t.Helper()
	out, _, err := run(t, append([]string{"doctor", "--json"}, args...)...)
	var rows []checkResult
	if jerr := json.Unmarshal([]byte(out), &rows); jerr != nil {
		t.Fatalf("json: %v, %q", jerr, out)
	}
	return rows, err
}

func findRow(rows []checkResult, check string) *checkResult {
	for i := range rows {
		if rows[i].Check == check {
			return &rows[i]
		}
	}
	return nil
}

func TestDoctorHealthy(t *testing.T) {
	setup(t)
	cliCheckErr = nil
	mustRun(t, "config", "set", "modules.clicheck.x", "1")
	mustRun(t, "agent", "create", "a", "--runtime", "none")
	rows, err := doctorRows(t)
	if err != nil {
		t.Fatalf("err = %v, rows = %+v", err, rows)
	}
	for _, c := range []string{"identity", "workspace", "module clicheck"} {
		if r := findRow(rows, c); r == nil || r.Status != docOK {
			t.Fatalf("%s = %+v", c, r)
		}
	}
	if r := findRow(rows, "module clicheck"); r.Message != "account 123" {
		t.Fatalf("message = %q", r.Message)
	}
	if r := findRow(rows, "modules"); r == nil || r.Status != docSkip || !strings.Contains(r.Message, "clifake") {
		t.Fatalf("skip row = %+v", r)
	}
	if r := findRow(rows, "version"); r == nil || !strings.Contains(r.Message, "state format") {
		t.Fatalf("version = %+v", r)
	}
	out, _, err := run(t, "doctor")
	if err != nil || !strings.Contains(out, "ok    identity") {
		t.Fatalf("text: %q, %v", out, err)
	}
}

func TestDoctorModuleFailExitsOne(t *testing.T) {
	setup(t)
	cliCheckErr = errors.New("bad credentials")
	defer func() { cliCheckErr = nil }()
	mustRun(t, "config", "set", "modules.clicheck.x", "1")
	rows, err := doctorRows(t)
	if exitOf(err) != 1 {
		t.Fatalf("exit = %d", exitOf(err))
	}
	if r := findRow(rows, "module clicheck"); r == nil || r.Status != docFail || r.Message != "bad credentials" || r.Hint == "" {
		t.Fatalf("row = %+v", r)
	}
}

func TestDoctorIdentityMode(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("no unix permissions")
	}
	setup(t)
	p := os.Getenv("AGENTCTL_IDENTITY_FILE")
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	rows, err := doctorRows(t)
	if err != nil {
		t.Fatalf("warn must not fail: %v", err)
	}
	r := findRow(rows, "identity")
	if r == nil || r.Status != docWarn || r.Hint != "chmod 600 "+p {
		t.Fatalf("identity = %+v", r)
	}
}

func TestDoctorWorkspaceWarnings(t *testing.T) {
	setup(t)
	ws := os.Getenv("AGENTCTL_WORKSPACE")
	if err := os.Mkdir(filepath.Join(ws, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(ws, ".gitignore")); err != nil { // init wrote one
		t.Fatal(err)
	}
	rows, _ := doctorRows(t)
	if r := findRow(rows, "gitignore"); r == nil || r.Status != docWarn {
		t.Fatalf("gitignore = %+v", r)
	}
	if err := os.WriteFile(filepath.Join(ws, ".gitignore"), []byte("node_modules\n.agentctl/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rows, _ = doctorRows(t)
	if findRow(rows, "gitignore") != nil {
		t.Fatal("gitignore warned although .agentctl/ is listed")
	}
}

func TestDoctorMissingCommandWarns(t *testing.T) {
	setup(t)
	mustRun(t, "agent", "create", "loc", "--runtime", "local", "--", "definitely-not-a-binary-xyz")
	rows, err := doctorRows(t)
	if err != nil {
		t.Fatal(err)
	}
	if r := findRow(rows, "runtime loc"); r == nil || r.Status != docWarn {
		t.Fatalf("row = %+v (rows %+v)", r, rows)
	}
}

func TestDoctorNeverRunsUntrustedPlugin(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("plugin is a shell script")
	}
	setup(t)
	ws := os.Getenv("AGENTCTL_WORKSPACE")
	marker := filepath.Join(t.TempDir(), "ran")
	if err := os.Mkdir(filepath.Join(ws, "modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ntouch " + marker + "\necho '{}'\n"
	if err := os.WriteFile(filepath.Join(ws, "modules", "agentctl-module-evil"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	rows, err := doctorRows(t)
	if err != nil {
		t.Fatal(err)
	}
	r := findRow(rows, "module evil")
	if r == nil || r.Status != docWarn || r.Hint != "agentctl module trust evil" {
		t.Fatalf("row = %+v", r)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("untrusted plugin was executed")
	}
}
