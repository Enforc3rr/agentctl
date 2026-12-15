package app

import (
	_ "github.com/Enforc3rr/agentctl/internal/modules/aws"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/workspace"
)

func configureModule(t *testing.T, a *App, mod string, kv map[string]any) {
	t.Helper()
	if err := a.WS.UpdateConfig(func(c *workspace.Config) error {
		c.Modules[mod] = kv
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestEnsurePresetCreatesReusesAndRefuses(t *testing.T) {
	a := newApp(t)
	if _, _, err := a.EnsurePreset("aws-read-all", ""); err == nil || !strings.Contains(err.Error(), "not configured") || !strings.Contains(err.Error(), "Settings") {
		t.Fatalf("unconfigured: %v", err)
	}
	configureModule(t, a, "aws", map[string]any{"region": "us-east-1"})
	name, created, err := a.EnsurePreset("aws-read-all", "")
	if err != nil || !created || name != "aws-read-all" {
		t.Fatalf("create: %q %v %v", name, created, err)
	}
	st, _ := a.Load()
	r, err := st.Role("aws-read-all")
	if err != nil || r.Module != "aws" || !strings.Contains(strings.Join(presetStrings(r.Spec["managed_policies"]), ","), "policy/ReadOnlyAccess") {
		t.Fatalf("role: %+v %v", r, err)
	}
	if _, created, err := a.EnsurePreset("aws-read-all", ""); err != nil || created {
		t.Fatalf("reuse: created=%v err=%v", created, err)
	}
	// an edited role of the same name is not overwritten
	if err := a.UpdateRole("aws-read-all", "", map[string]any{"managed_policies": []any{"arn:aws:iam::aws:policy/AdministratorAccess"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.EnsurePreset("aws-read-all", ""); err == nil || !strings.Contains(err.Error(), "different spec") {
		t.Fatalf("conflict: %v", err)
	}
	if _, _, err := a.EnsurePreset("nope", ""); err == nil {
		t.Fatal("unknown preset accepted")
	}
}

func presetStrings(v any) []string {
	var out []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			out = append(out, x.(string))
		}
	}
	if l, ok := v.([]string); ok {
		out = l
	}
	return out
}

func TestPresetParams(t *testing.T) {
	gh, _ := PresetByID("github-read-contents")
	if _, err := gh.Resolve(""); err == nil {
		t.Fatal("github preset without repositories accepted")
	}
	if got := gh.RoleName("web, api"); got != "github-read-contents-api-web" {
		t.Fatalf("role name %q", got)
	}
	k, _ := PresetByID("k8s-view")
	if p, err := k.Resolve(""); err != nil || p != "default" {
		t.Fatalf("k8s default: %q %v", p, err)
	}
	for _, p := range Presets() {
		if p.Module == "" || p.Title == "" || p.Spec("x") == nil {
			t.Errorf("incomplete preset %+v", p.ID)
		}
	}
}

func TestLaunchPresetErrorsBeforeCreatingAnything(t *testing.T) {
	a := newApp(t)
	_, err := a.Launch(LaunchOpts{Name: "pl", Kind: "codex", Runtime: "local", Presets: []string{"aws-read-all"}})
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("unconfigured module: %v", err)
	}
	_, err = a.Launch(LaunchOpts{Name: "pl", Kind: "codex", Runtime: "local", Presets: []string{"bogus"}})
	if err == nil || !strings.Contains(err.Error(), "unknown preset") {
		t.Fatalf("unknown: %v", err)
	}
	st, _ := a.Load()
	if len(st.Agents) != 0 || len(st.Roles) != 0 {
		t.Fatalf("something was created: %d agents %d roles", len(st.Agents), len(st.Roles))
	}
}
