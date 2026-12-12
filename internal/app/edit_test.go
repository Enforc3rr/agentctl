package app

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// The shared fake edits and reports usage over its "perms" key.
func (f *fakeModule) AddPermissions(spec map[string]any, ids []string) (map[string]any, error) {
	out := module.CopySpec(spec)
	module.SetList(out, "perms", module.AddToList(module.StrList(spec, "perms"), ids))
	return out, nil
}

func (f *fakeModule) RemovePermissions(spec map[string]any, ids []string) (map[string]any, error) {
	left, missing := module.RemoveFromList(module.StrList(spec, "perms"), ids)
	if len(missing) > 0 {
		return nil, module.NotInRole(missing)
	}
	out := module.CopySpec(spec)
	module.SetList(out, "perms", left)
	return out, nil
}

var (
	fakeUsage    *module.Usage
	fakeUsageErr error
)

func (f *fakeModule) Usage(*module.Env, module.Target) (*module.Usage, error) {
	return fakeUsage, fakeUsageErr
}

// plainModule has neither optional interface (like a plugin).
type plainModule struct{}

func init() { module.Register(plainModule{}) }

func (plainModule) Info() module.Info                                        { return module.Info{Name: "plain"} }
func (plainModule) ValidateRole(*module.Env, map[string]any) error           { return nil }
func (plainModule) Catalog(*module.Env, string) ([]module.Permission, error) { return nil, nil }
func (plainModule) Bind(*module.Env, module.Target, bool) ([]module.Change, map[string]string, error) {
	return nil, map[string]string{}, nil
}
func (plainModule) Unbind(*module.Env, module.Target, bool) ([]module.Change, error) { return nil, nil }
func (plainModule) Credentials(*module.Env, module.Target) (*module.Credentials, error) {
	return &module.Credentials{}, nil
}
func (plainModule) Effective(*module.Env, module.Target) ([]string, error) { return nil, nil }

func TestEditRolePermissions(t *testing.T) {
	a := newApp(t)
	// The fake cloud is process-global: don't leak the resource into later
	// tests (or later -count iterations) that reuse the same names.
	t.Cleanup(func() {
		fake.mu.Lock()
		delete(fake.resources, "res-ea-er")
		fake.mu.Unlock()
	})
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "ea", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateRole("er", "fake", "", map[string]any{"perms": []any{"read"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Bind("ea", "er", ""); err != nil {
		t.Fatal(err)
	}
	spec, bound, err := a.EditRolePermissions("er", []string{"write", "read"}, nil)
	if err != nil || bound != 1 {
		t.Fatalf("add = %v, %d, %v", spec, bound, err)
	}
	if got := module.StrList(spec, "perms"); !reflect.DeepEqual(got, []string{"read", "write"}) {
		t.Fatalf("perms = %v", got)
	}
	if _, _, err := a.EditRolePermissions("er", []string{"admin"}, []string{"read"}); err != nil {
		t.Fatal(err)
	}
	st, _ := a.Load()
	r, _ := st.Role("er")
	if got := module.StrList(r.Spec, "perms"); !reflect.DeepEqual(got, []string{"write", "admin"}) {
		t.Fatalf("stored perms = %v", got)
	}
	last := st.Audit[len(st.Audit)-1]
	if last.Action != "role.update" || last.Target != "er" || last.Detail != "+admin,-read" {
		t.Fatalf("audit = %+v", last)
	}
	// Absent id and a result the module rejects change nothing.
	if _, _, err := a.EditRolePermissions("er", nil, []string{"nope"}); err == nil || !strings.Contains(err.Error(), "nope is not in this role") {
		t.Fatalf("remove absent: %v", err)
	}
	if _, _, err := a.EditRolePermissions("er", nil, []string{"write", "admin"}); err == nil || !strings.Contains(err.Error(), "invalid fake role spec") {
		t.Fatalf("remove all: %v", err)
	}
	st, _ = a.Load()
	r, _ = st.Role("er")
	if got := module.StrList(r.Spec, "perms"); len(got) != 2 {
		t.Fatalf("failed edit changed the role: %v", got)
	}
	if _, _, err := a.EditRolePermissions("missing", []string{"x"}, nil); err == nil {
		t.Fatal("unknown role accepted")
	}
}

func TestEditRolePermissionsPluginLike(t *testing.T) {
	a := newApp(t)
	if _, err := a.CreateRole("pr", "plain", "", map[string]any{"x": 1}); err != nil {
		t.Fatal(err)
	}
	_, _, err := a.EditRolePermissions("pr", []string{"x"}, nil)
	if err == nil || err.Error() != "module plain does not support role add/remove: use role update" {
		t.Fatalf("err = %v", err)
	}
}

func TestUnusedPermissions(t *testing.T) {
	a := newApp(t)
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "ua", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateRole("ur", "fake", "", map[string]any{"perms": []any{"read", "write"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateRole("up", "plain", "", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{"ur", "up"} {
		if _, err := a.Bind("ua", r, ""); err != nil {
			t.Fatal(err)
		}
	}
	recent := time.Now().Add(-24 * time.Hour)
	old := time.Now().Add(-200 * 24 * time.Hour)
	fakeUsage = &module.Usage{Note: "a note", Items: []module.UsageItem{
		{Permission: "read", Used: true, LastUsed: &recent},
		{Permission: "write", Used: true, LastUsed: &old},
		{Permission: "other"},
	}}
	fakeUsageErr = nil
	// Backdate the bindings: a binding younger than --since gets no suggestions.
	if err := a.WS.Update(func(st *model.State) error {
		for _, b := range st.Bindings {
			b.CreatedAt = time.Now().Add(-120 * 24 * time.Hour)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reps, err := a.UnusedPermissions("ua", 90*24*time.Hour)
	if err != nil || len(reps) != 2 {
		t.Fatalf("reps = %+v, %v", reps, err)
	}
	fk, pl := reps[0], reps[1]
	if fk.Module != "fake" || pl.Module != "plain" {
		t.Fatalf("order: %s, %s", fk.Module, pl.Module)
	}
	if pl.Message != "not supported for plain" {
		t.Fatalf("plain = %+v", pl)
	}
	var order []string
	for _, r := range fk.Rows {
		order = append(order, r.Permission)
	}
	if !reflect.DeepEqual(order, []string{"write", "other", "read"}) || fk.Rows[2].Unused || !fk.Rows[0].Unused || !fk.Rows[1].Unused {
		t.Fatalf("rows = %+v", fk.Rows)
	}
	// "other" is not in the spec: only "write" can be suggested.
	// It is also covered by no spec id, so the note says why it isn't suggested.
	if !reflect.DeepEqual(fk.Suggest, []string{"write"}) || !strings.HasPrefix(fk.Note, "a note; ") || !strings.Contains(fk.Note, "can't be trimmed") {
		t.Fatalf("suggest = %v, note = %q", fk.Suggest, fk.Note)
	}
	// A failing binding is reported, not fatal.
	fakeUsageErr = errors.New("boom")
	reps, err = a.UnusedPermissions("ua", time.Hour)
	if err != nil || reps[0].Error != "boom" {
		t.Fatalf("reps = %+v, %v", reps, err)
	}
	fakeUsage, fakeUsageErr = nil, nil
}

func TestCoversService(t *testing.T) {
	cases := []struct {
		perm, id string
		want     bool
	}{
		{"s3", "s3:*", true}, {"s3", "S3:GetObject", true}, {"s3", "ec2:*", false},
		{"s3:GetObject", "s3:GetObject", true}, {"s3:GetObject", "s3:*", false},
	}
	for _, c := range cases {
		if got := covers(c.perm, c.id); got != c.want {
			t.Errorf("covers(%q, %q) = %v", c.perm, c.id, got)
		}
	}
}

func TestSpecDiff(t *testing.T) {
	old := map[string]any{"a": 1, "b": []any{"x"}, "c": "same"}
	next := map[string]any{"b": []any{"x", "y"}, "c": "same", "d": true}
	if got := specDiff(old, next); got != "~b +d -a" {
		t.Fatalf("diff = %q", got)
	}
	if got := specDiff(old, old); got != "" {
		t.Fatalf("unchanged diff = %q", got)
	}
}
