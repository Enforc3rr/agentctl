package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

func (cliFake) AddPermissions(spec map[string]any, ids []string) (map[string]any, error) {
	out := module.CopySpec(spec)
	module.SetList(out, "perms", module.AddToList(module.StrList(spec, "perms"), ids))
	return out, nil
}

func (cliFake) RemovePermissions(spec map[string]any, ids []string) (map[string]any, error) {
	left, missing := module.RemoveFromList(module.StrList(spec, "perms"), ids)
	if len(missing) > 0 {
		return nil, module.NotInRole(missing)
	}
	out := module.CopySpec(spec)
	module.SetList(out, "perms", left)
	return out, nil
}

var cliFakeUsage *module.Usage

func (cliFake) Usage(*module.Env, module.Target) (*module.Usage, error) { return cliFakeUsage, nil }

// cliPlain has none of the optional interfaces, like a plugin.
type cliPlain struct{}

func init() { module.Register(cliPlain{}) }

func (cliPlain) Info() module.Info                                        { return module.Info{Name: "cliplain"} }
func (cliPlain) ValidateRole(*module.Env, map[string]any) error           { return nil }
func (cliPlain) Catalog(*module.Env, string) ([]module.Permission, error) { return nil, nil }
func (cliPlain) Bind(e *module.Env, t module.Target, dry bool) ([]module.Change, map[string]string, error) {
	return cliFake{}.Bind(e, t, dry)
}
func (cliPlain) Unbind(e *module.Env, t module.Target, dry bool) ([]module.Change, error) {
	return cliFake{}.Unbind(e, t, dry)
}
func (cliPlain) Credentials(e *module.Env, t module.Target) (*module.Credentials, error) {
	return cliFake{}.Credentials(e, t)
}
func (cliPlain) Effective(*module.Env, module.Target) ([]string, error) { return nil, nil }

func TestRoleAddRemove(t *testing.T) {
	setup(t)
	for _, args := range [][]string{
		{"agent", "create", "bot", "--runtime", "none"},
		{"role", "create", "r1", "-m", "clifake", "--set", "perms=[read]"},
		{"bind", "bot", "r1"},
	} {
		if _, _, err := run(t, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	out, _, err := run(t, "role", "add", "r1", "write")
	if err != nil || !strings.Contains(out, "Added 1 permission(s) to r1. 1 agent(s) are bound: run `agentctl sync` to apply.") {
		t.Fatalf("add: %q, %v", out, err)
	}
	out, _, _ = run(t, "role", "show", "r1")
	if !strings.Contains(out, "- read") || !strings.Contains(out, "- write") {
		t.Fatalf("show: %s", out)
	}
	// Adding again is a no-op.
	if _, _, err := run(t, "role", "add", "r1", "write"); err != nil {
		t.Fatal(err)
	}
	out, _, err = run(t, "--json", "role", "remove", "r1", "write")
	var spec map[string]any
	if err != nil || json.Unmarshal([]byte(out), &spec) != nil || strings.Join(module.StrList(spec, "perms"), ",") != "read" {
		t.Fatalf("remove --json: %q, %v", out, err)
	}
	_, _, err = run(t, "role", "remove", "r1", "write")
	if err == nil || !strings.Contains(err.Error(), "write is not in this role") {
		t.Fatalf("remove absent: %v", err)
	}
}

func TestRoleAddChecksNewIDsOnly(t *testing.T) {
	setup(t)
	if _, _, err := run(t, "role", "create", "r1", "-m", "clifake", "--set", "perms=[oldtypo]", "--no-check"); err != nil {
		t.Fatal(err)
	}
	_, _, err := run(t, "role", "add", "r1", "wirte")
	if err == nil || !strings.Contains(err.Error(), `unknown permission "wirte" (did you mean write?)`) || !strings.Contains(err.Error(), "--no-check") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "oldtypo") {
		t.Fatalf("checked an old id: %v", err)
	}
	if _, _, err := run(t, "role", "add", "r1", "wirte", "--no-check"); err != nil {
		t.Fatalf("--no-check: %v", err)
	}
	if _, _, err := run(t, "role", "add", "r1", "read"); err != nil {
		t.Fatal(err)
	}
}

func TestRoleAddUnsupportedModule(t *testing.T) {
	setup(t)
	if _, _, err := run(t, "role", "create", "p1", "-m", "cliplain", "--set", "perms=[read]"); err != nil {
		t.Fatal(err)
	}
	_, _, err := run(t, "role", "add", "p1", "read")
	if err == nil || err.Error() != "module cliplain does not support role add/remove: use role update" {
		t.Fatalf("add: %v", err)
	}
	_, _, err = run(t, "role", "remove", "p1", "read")
	if err == nil || !strings.Contains(err.Error(), "does not support role add/remove") {
		t.Fatalf("remove: %v", err)
	}
}

func TestUnusedCommand(t *testing.T) {
	setup(t)
	for _, args := range [][]string{
		{"agent", "create", "bot", "--runtime", "none"},
		{"role", "create", "r1", "-m", "clifake", "--set", "perms=[read, write]"},
		{"role", "create", "p1", "-m", "cliplain", "--set", "perms=[read]"},
		{"bind", "bot", "r1"},
		{"bind", "bot", "p1"},
	} {
		if _, _, err := run(t, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	recent := time.Now().Add(-time.Hour)
	cliFakeUsage = &module.Usage{Note: "tracking note", Items: []module.UsageItem{
		{Permission: "read", Used: true, LastUsed: &recent},
		{Permission: "write"},
	}}
	defer func() { cliFakeUsage = nil }()
	// Just bound: too young to judge, so nothing is suggested.
	out, _, err := run(t, "unused", "bot", "--since", "30d")
	if err != nil || strings.Contains(out, "Consider:") || !strings.Contains(out, "within the --since window") {
		t.Fatalf("young binding: %v\n%s", err, out)
	}
	old := time.Now().Add(-60 * 24 * time.Hour)
	updateBindings(t, func(_ *model.State, b *model.Binding) { b.CreatedAt = old })
	out, _, err = run(t, "unused", "bot", "--since", "30d")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"clifake / r1", "Unused (not used in the last 30d):", "never        write", "Used: read (", "Consider: agentctl role remove r1 write", "Note: tracking note"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if i, j := strings.Index(out, "never"), strings.Index(out, "Used:"); i > j {
		t.Fatalf("unused should come first:\n%s", out)
	}
	if !strings.Contains(out, "cliplain / p1\n  not supported for cliplain") {
		t.Fatalf("plain row:\n%s", out)
	}
	out, _, err = run(t, "--json", "unused", "bot")
	var reps []map[string]any
	if err != nil || json.Unmarshal([]byte(out), &reps) != nil || len(reps) != 2 {
		t.Fatalf("json: %q, %v", out, err)
	}
	if _, _, err := run(t, "unused", "bot", "--since", "soon"); err == nil {
		t.Fatal("bad --since accepted")
	}
	// Every permission unused: suggest unbinding, not emptying a shared role.
	cliFakeUsage = &module.Usage{Items: []module.UsageItem{{Permission: "read"}, {Permission: "write"}}}
	out, _, _ = run(t, "unused", "bot", "--since", "30d")
	if strings.Contains(out, "Consider:") || !strings.Contains(out, "agentctl unbind bot r1") {
		t.Fatalf("all unused:\n%s", out)
	}
}

func TestRoleAddNoOp(t *testing.T) {
	setup(t)
	if _, _, err := run(t, "role", "create", "r", "-m", "clifake", "--set", "perms=[read]"); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "role", "add", "r", "read")
	if err != nil || !strings.Contains(out, "nothing changed") {
		t.Fatalf("no-op add: %q, %v", out, err)
	}
	audit, _, _ := run(t, "audit")
	if strings.Count(audit, "role.update") != 0 {
		t.Fatalf("no-op add was audited:\n%s", audit)
	}
}

func TestRoleUpdateUnset(t *testing.T) {
	setup(t)
	mustRun(t, "role", "create", "un", "-m", "clifake", "--set", "perms=read", "--set", "extra.a=1", "--set", "extra.b=2")
	mustRun(t, "role", "update", "un", "--unset", "extra.a")
	out, _, _ := run(t, "role", "show", "un")
	if strings.Contains(out, "a: 1") || !strings.Contains(out, "b: 2") {
		t.Fatalf("after unset extra.a: %s", out)
	}
	_, _, err := run(t, "role", "update", "un", "--unset", "nope")
	if err == nil || !strings.Contains(err.Error(), "no such key") {
		t.Fatalf("unset missing key err = %v", err)
	}
}

func TestRoleUpdateDottedSetKeepsSiblings(t *testing.T) {
	setup(t)
	mustRun(t, "role", "create", "ds", "-m", "clifake", "--set", "perms=read", "--set", "extra.a=1", "--set", "extra.b=2")
	mustRun(t, "role", "update", "ds", "--set", "extra.c=3")
	out, _, _ := run(t, "role", "show", "ds")
	for _, want := range []string{"a: 1", "b: 2", "c: 3"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q after dotted --set:\n%s", want, out)
		}
	}
	// --set and --unset on siblings in one command.
	mustRun(t, "role", "update", "ds", "--set", "extra.d=4", "--unset", "extra.a")
	out, _, _ = run(t, "role", "show", "ds")
	if strings.Contains(out, "a: 1") || !strings.Contains(out, "d: 4") || !strings.Contains(out, "b: 2") {
		t.Fatalf("after set+unset:\n%s", out)
	}
	audit, _, _ := run(t, "audit")
	if !strings.Contains(audit, "~extra") {
		t.Fatalf("audit has no spec diff:\n%s", audit)
	}
}

func TestRoleUpdateDottedSetThroughScalarAndNoOp(t *testing.T) {
	setup(t)
	mustRun(t, "role", "create", "sc", "-m", "clifake", "--set", "perms=read", "--set", "owner=acme")
	_, _, err := run(t, "role", "update", "sc", "--set", "owner.x=1")
	if err == nil || !strings.Contains(err.Error(), "not a map") {
		t.Fatalf("dotted set through scalar err = %v", err)
	}
	before, _, _ := run(t, "audit")
	out, _, err := run(t, "role", "update", "sc", "--set", "owner=acme")
	if err != nil || !strings.Contains(out, "nothing changed") {
		t.Fatalf("no-op update: %q, %v", out, err)
	}
	after, _, _ := run(t, "audit")
	if strings.Count(after, "role.update") != strings.Count(before, "role.update") {
		t.Fatalf("no-op update was audited:\n%s", after)
	}
}

func TestTruncRunesKeepsUTF8Valid(t *testing.T) {
	in := strings.Repeat("é", 100)
	got := truncRunes(in, 80)
	if !utf8.ValidString(got) || len([]rune(got)) != 80 || !strings.HasSuffix(got, "...") {
		t.Fatalf("bad truncation: %q", got)
	}
	if truncRunes("short", 80) != "short" {
		t.Fatal("short string changed")
	}
}
