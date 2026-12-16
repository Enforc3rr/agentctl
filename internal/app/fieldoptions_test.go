package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// optModule offers choices for one field and counts the calls.
type optModule struct {
	fakeModule
	calls atomic.Int32
	errV  atomic.Pointer[error]
	slow  atomic.Bool
}

var optFake = &optModule{}

func init() { module.Register(optFake) }

func (*optModule) Info() module.Info {
	return module.Info{Name: "zzzopts", RoleSpec: []module.Field{{Name: "account", Type: "string"}, {Name: "other", Type: "string"}}}
}
func (*optModule) OptionFields() []string { return []string{"account"} }
func (o *optModule) FieldOptions(env *module.Env, field string) ([]module.FieldOption, error) {
	o.calls.Add(1)
	if o.slow.Load() {
		<-env.Ctx.Done()
		return nil, env.Ctx.Err()
	}
	if e := o.errV.Load(); e != nil && *e != nil {
		return nil, *e
	}
	return []module.FieldOption{{Value: "prod", Label: "prod (1)", Hint: "configured"}}, nil
}

func TestFieldOptionsCachesSuccessOnly(t *testing.T) {
	a := newApp(t)
	optFake.calls.Store(0)
	e := errors.New("boom")
	optFake.errV.Store(&e)
	optFake.slow.Store(false)
	if _, err := a.FieldOptions(context.Background(), "zzzopts", "account"); err == nil {
		t.Fatal("the error was swallowed")
	}
	optFake.errV.Store(nil)
	for i := 0; i < 3; i++ {
		o, err := a.FieldOptions(context.Background(), "zzzopts", "account")
		if err != nil || len(o) != 1 || o[0].Value != "prod" {
			t.Fatalf("%+v, %v", o, err)
		}
		o[0].Value = "changed" // a caller cannot corrupt the cache
	}
	if n := optFake.calls.Load(); n != 2 { // the failure, then one success
		t.Fatalf("calls = %d", n)
	}
}

func TestFieldOptionsNoSuggestionsAndTimeout(t *testing.T) {
	a := newApp(t)
	for _, c := range []struct{ mod, field string }{{"zzzopts", "other"}, {"fake", "account"}} {
		if o, err := a.FieldOptions(context.Background(), c.mod, c.field); o != nil || err != nil {
			t.Fatalf("%v: %+v, %v", c, o, err)
		}
	}
	if _, err := a.FieldOptions(context.Background(), "nope", "x"); err == nil {
		t.Fatal("unknown module accepted")
	}
	if got := a.FieldOptionFields("zzzopts"); len(got) != 1 || got[0] != "account" {
		t.Fatalf("fields: %v", got)
	}
	if got := a.FieldOptionFields("fake"); got != nil {
		t.Fatalf("fields: %v", got)
	}
	old := fieldOptionsTimeout
	fieldOptionsTimeout = 50 * time.Millisecond
	defer func() { fieldOptionsTimeout = old }()
	optFake.slow.Store(true)
	defer optFake.slow.Store(false)
	start := time.Now()
	if _, err := a.FieldOptions(context.Background(), "zzzopts", "account"); err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("err = %v after %s", err, time.Since(start))
	}
}

func (o *optModule) ResolveOption(_ *module.Env, _ string, f module.FieldOption, _ bool) (module.FieldOption, error) {
	if e := o.errV.Load(); e != nil && *e != nil {
		return f, *e
	}
	f.Unresolved, f.Label = false, "resolved"
	return f, nil
}

func TestResolveFieldOptionAndAddConfigEntry(t *testing.T) {
	a := newApp(t)
	optFake.errV.Store(nil)
	got, err := a.ResolveFieldOption(context.Background(), "zzzopts", "account", module.FieldOption{Value: "p", Unresolved: true}, false)
	if err != nil || got.Unresolved || got.Label != "resolved" {
		t.Fatalf("%+v, %v", got, err)
	}
	if got, _ := a.ResolveFieldOption(context.Background(), "zzzopts", "account", module.FieldOption{Value: "p", Label: "x"}, false); got.Label != "x" {
		t.Fatal("a resolved option was touched")
	}
	e := errors.New("sts failed")
	optFake.errV.Store(&e)
	defer optFake.errV.Store(nil)
	if _, err := a.ResolveFieldOption(context.Background(), "zzzopts", "account", module.FieldOption{Value: "p", Unresolved: true}, false); err == nil {
		t.Fatal("error swallowed")
	}

	ce := module.ConfigEntry{Key: "accounts", Entry: map[string]any{"name": "sandbox", "id": "444444444444", "profile": "sandbox"}}
	if err := a.AddConfigEntry("zzzopts", ce); err != nil {
		t.Fatal(err)
	}
	if err := a.AddConfigEntry("zzzopts", ce); err == nil {
		t.Fatal("duplicate accepted")
	}
	ws, err := workspace.Open(a.WS.Dir)
	if err != nil {
		t.Fatal(err)
	}
	l, _ := ws.ModuleConfig("zzzopts")["accounts"].([]any)
	m, _ := l[0].(map[string]any)
	if len(l) != 1 || m["id"] != "444444444444" || m["profile"] != "sandbox" {
		t.Fatalf("saved: %#v", l)
	}
}

// An edit of agentctl.yaml made elsewhere (another process, an editor) is a
// cache miss.
func TestFieldOptionsCacheFollowsConfigFile(t *testing.T) {
	a := newApp(t)
	optFake.errV.Store(nil)
	optFake.calls.Store(0)
	for i := 0; i < 2; i++ {
		if _, err := a.FieldOptions(context.Background(), "zzzopts", "account"); err != nil {
			t.Fatal(err)
		}
	}
	if n := optFake.calls.Load(); n != 1 {
		t.Fatalf("calls = %d, want 1 (cached)", n)
	}
	path := filepath.Join(a.WS.Dir, workspace.ConfigFile)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, []byte("\n# edited elsewhere\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.FieldOptions(context.Background(), "zzzopts", "account"); err != nil {
		t.Fatal(err)
	}
	if n := optFake.calls.Load(); n != 2 {
		t.Fatalf("calls = %d, want 2 after the file changed", n)
	}
}

func (o *optModule) CheckConfigEntry(key string, e map[string]any, existing []map[string]any) error {
	if n, _ := e["name"].(string); strings.Contains(n, " ") {
		return errors.New("bad name")
	}
	for _, x := range existing {
		if x["id"] == e["id"] {
			return errors.New("duplicate id")
		}
	}
	return nil
}

func TestAddConfigEntryRunsTheModulesCheck(t *testing.T) {
	a := newApp(t)
	if err := a.AddConfigEntry("zzzopts", module.ConfigEntry{Key: "accounts", Entry: map[string]any{"name": "a b", "id": "1"}}); err == nil {
		t.Fatal("a bad entry was written")
	}
	if err := a.AddConfigEntry("zzzopts", module.ConfigEntry{Key: "accounts", Entry: map[string]any{"name": "ok", "id": "1"}}); err != nil {
		t.Fatal(err)
	}
	if err := a.AddConfigEntry("zzzopts", module.ConfigEntry{Key: "accounts", Entry: map[string]any{"name": "other", "id": "1"}}); err == nil {
		t.Fatal("a duplicate id was written")
	}
}

// A choice that needs consent is not resolved without it.
func TestResolveFieldOptionNeedsConsent(t *testing.T) {
	a := newApp(t)
	optFake.errV.Store(nil)
	o := module.FieldOption{Value: "risky", Unresolved: true, Confirm: "Look up risky? This runs its credential_process."}
	if got, err := a.ResolveFieldOption(context.Background(), "zzzopts", "account", o, false); err == nil || !got.Unresolved {
		t.Fatalf("resolved without consent: %+v, %v", got, err)
	}
	if got, err := a.ResolveFieldOption(context.Background(), "zzzopts", "account", o, true); err != nil || got.Unresolved {
		t.Fatalf("with consent: %+v, %v", got, err)
	}
}
