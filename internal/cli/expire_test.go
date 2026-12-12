package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// cliFake is a minimal module with a two-entry catalogue.
type cliFake struct{}

var cliFakeUnbinds int

// Controls for cliFake's dry-run plan: in sync (noop), or a plan error.
var (
	cliFakeInSync  bool
	cliFakePlanErr error
)

func init() { module.Register(cliFake{}) }

func (cliFake) Info() module.Info { return module.Info{Name: "clifake"} }
func (cliFake) ValidateRole(*module.Env, map[string]any) error {
	return nil
}
func (cliFake) Catalog(_ *module.Env, q string) ([]module.Permission, error) {
	return module.Filter([]module.Permission{{ID: "read", Kind: "scope"}, {ID: "write", Kind: "scope"}}, q), nil
}
func (cliFake) RolePermissions(spec map[string]any) []string { return module.StrList(spec, "perms") }
func (cliFake) Bind(_ *module.Env, t module.Target, dry bool) ([]module.Change, map[string]string, error) {
	if dry && cliFakePlanErr != nil {
		return nil, nil, cliFakePlanErr
	}
	if dry && cliFakeInSync {
		return []module.Change{{Op: "noop", Resource: "res-" + t.Agent.Name}}, map[string]string{"r": "1"}, nil
	}
	return []module.Change{{Op: "create", Resource: "res-" + t.Agent.Name}}, map[string]string{"r": "1"}, nil
}
func (cliFake) Unbind(_ *module.Env, _ module.Target, dry bool) ([]module.Change, error) {
	if !dry {
		cliFakeUnbinds++
	}
	return []module.Change{{Op: "delete", Resource: "res"}}, nil
}

// cliFakeCredErr makes cliFake fail to issue credentials.
var cliFakeCredErr error

func (cliFake) Credentials(*module.Env, module.Target) (*module.Credentials, error) {
	if cliFakeCredErr != nil {
		return nil, cliFakeCredErr
	}
	return &module.Credentials{}, nil
}
func (cliFake) Effective(*module.Env, module.Target) ([]string, error) { return nil, nil }

// run executes agentctl with args in a fresh workspace dir set up by setup.
func run(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	root := NewRoot()
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(append([]string{"--yes"}, args...))
	err := root.Execute()
	return out.String(), errb.String(), err
}

func setup(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(dir, "id.txt"))
	t.Setenv("AGENTCTL_CACHE_DIR", filepath.Join(dir, "cache"))
	ws := filepath.Join(dir, "ws")
	if _, err := workspace.Init(ws, "test", "tester"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_WORKSPACE", ws)
	cliFakeUnbinds = 0
	cliFakeInSync, cliFakePlanErr, cliFakeCredErr = false, nil, nil
}

func TestParseExpiry(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	ok := map[string]time.Duration{"4h": 4 * time.Hour, "30m": 30 * time.Minute, "2d": 48 * time.Hour, "1d12h": 36 * time.Hour, "90d": 90 * 24 * time.Hour}
	for in, d := range ok {
		got, err := parseExpiry(in, "", now)
		if err != nil || !got.Equal(now.Add(d)) {
			t.Errorf("--for %s = %v, %v", in, got, err)
		}
	}
	for _, in := range []string{"91d", "-1h", "0s", "abc", "d", "2x"} {
		if _, err := parseExpiry(in, "", now); err == nil {
			t.Errorf("--for %s accepted", in)
		}
	}
	if got, err := parseExpiry("", "2026-01-01T18:00:00Z", now); err != nil || got.Hour() != 18 {
		t.Errorf("--until = %v, %v", got, err)
	}
	for _, in := range []string{"2025-12-31T18:00:00Z", "2026-06-01T00:00:00Z", "tomorrow"} {
		if _, err := parseExpiry("", in, now); err == nil {
			t.Errorf("--until %s accepted", in)
		}
	}
	if _, err := parseExpiry("1h", "2026-01-01T18:00:00Z", now); err == nil {
		t.Error("--for with --until accepted")
	}
	if got, err := parseExpiry("", "", now); err != nil || got != nil {
		t.Errorf("no flags = %v, %v", got, err)
	}
}

func TestRoleCheckRejectsTypoAndNoCheckBypasses(t *testing.T) {
	setup(t)
	_, _, err := run(t, "role", "create", "typo", "-m", "clifake", "--set", "perms=[wirte]")
	if err == nil || !strings.Contains(err.Error(), `unknown permission "wirte" (did you mean write?)`) || !strings.Contains(err.Error(), "--no-check") {
		t.Fatalf("err = %v", err)
	}
	if _, _, err := run(t, "role", "create", "typo", "-m", "clifake", "--set", "perms=[wirte]", "--no-check"); err != nil {
		t.Fatalf("--no-check: %v", err)
	}
	if _, _, err := run(t, "role", "create", "good", "-m", "clifake", "--set", "perms=[read]"); err != nil {
		t.Fatal(err)
	}
	_, _, err = run(t, "role", "update", "good", "--set", "perms=[raed]")
	if err == nil || !strings.Contains(err.Error(), "did you mean read?") {
		t.Fatalf("update err = %v", err)
	}
	if _, _, err := run(t, "role", "update", "good", "--set", "perms=[raed]", "--no-check"); err != nil {
		t.Fatalf("update --no-check: %v", err)
	}
}

func TestBindForAndExpire(t *testing.T) {
	setup(t)
	for _, args := range [][]string{
		{"agent", "create", "bot", "--runtime", "none"},
		{"role", "create", "r1", "-m", "clifake", "--set", "perms=[read]"},
		{"role", "create", "r2", "-m", "clifake", "--set", "perms=[read]"},
		{"bind", "bot", "r1", "--for", "2d"},
		{"bind", "bot", "r2"},
	} {
		if _, _, err := run(t, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if _, _, err := run(t, "bind", "bot", "r1", "--for", "100d"); err == nil {
		t.Fatal("100d accepted")
	}
	if _, _, err := run(t, "bind", "bot", "r1", "--until", "2020-01-01T00:00:00Z"); err == nil {
		t.Fatal("past --until accepted")
	}
	out, _, err := run(t, "expire")
	if err != nil || !strings.Contains(out, "No expired bindings") {
		t.Fatalf("expire with nothing expired: %q, %v", out, err)
	}
	perms, _, _ := run(t, "perms", "bot")
	if !strings.Contains(perms, "role r1  (expires in ") {
		t.Fatalf("perms = %q", perms)
	}

	// Make r1 expire.
	past := time.Now().Add(-time.Minute)
	ws, err := workspace.Open(os.Getenv("AGENTCTL_WORKSPACE"))
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Update(func(st *model.State) error {
		for _, b := range st.Bindings {
			if st.RoleByID(b.RoleID).Name == "r1" {
				b.ExpiresAt = &past
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	out, _, err = run(t, "expire", "--dry-run")
	if err != nil || !strings.Contains(out, "bot / r1") || cliFakeUnbinds != 0 {
		t.Fatalf("dry run: %q, %v, unbinds=%d", out, err, cliFakeUnbinds)
	}
	out, _, err = run(t, "expire")
	if err != nil || !strings.Contains(out, "Removed  bot / r1") || cliFakeUnbinds != 1 {
		t.Fatalf("expire: %q, %v, unbinds=%d", out, err, cliFakeUnbinds)
	}
	st, _ := ws.Load()
	if len(st.Bindings) != 1 || st.RoleByID(st.Bindings[0].RoleID).Name != "r2" {
		t.Fatalf("bindings left: %+v", st.Bindings)
	}
}

func TestDescriptionOnlyUpdateNotBlocked(t *testing.T) {
	setup(t)
	if _, _, err := run(t, "role", "create", "r", "-m", "clifake", "--set", "perms=[wirte]", "--no-check"); err != nil {
		t.Fatal(err)
	}
	// The unknown id was saved deliberately earlier; editing the text must still work.
	if _, _, err := run(t, "role", "update", "r", "--description", "just the text"); err != nil {
		t.Fatalf("description-only update blocked: %v", err)
	}
	// A newly added unknown id is still caught.
	if _, _, err := run(t, "role", "update", "r", "--set", "perms=[wirte, raed]"); err == nil || !strings.Contains(err.Error(), `"raed"`) || strings.Contains(err.Error(), `"wirte"`) {
		t.Fatalf("update with a new typo: %v", err)
	}
}

func TestRebindExpired(t *testing.T) {
	setup(t)
	for _, args := range [][]string{
		{"agent", "create", "bot", "--runtime", "none"},
		{"role", "create", "r1", "-m", "clifake", "--set", "perms=[read]"},
		{"bind", "bot", "r1", "--for", "1h"},
	} {
		if _, _, err := run(t, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	ws, err := workspace.Open(os.Getenv("AGENTCTL_WORKSPACE"))
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute)
	if err := ws.Update(func(st *model.State) error {
		st.Bindings[0].ExpiresAt = &past
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "bind", "bot", "r1"); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("re-bind of an expired binding without --for: %v", err)
	}
	if _, _, err := run(t, "bind", "bot", "r1", "--permanent", "--for", "1h"); err == nil {
		t.Fatal("--permanent with --for accepted")
	}
	if _, _, err := run(t, "bind", "bot", "r1", "--permanent"); err != nil {
		t.Fatal(err)
	}
	st, err := ws.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Bindings[0].ExpiresAt != nil {
		t.Fatalf("--permanent left expiry %v", st.Bindings[0].ExpiresAt)
	}
}
