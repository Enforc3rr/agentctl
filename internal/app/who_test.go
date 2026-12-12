package app

import (
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

func TestPermMatches(t *testing.T) {
	yes := [][2]string{
		{"s3:GetObject", "s3:GetObject"},
		{"s3:GetObject", "S3:getobject"},
		{"s3:*", "s3:GetObject"},
		{"s3:GetObject", "s3:Get*"},
		{"*", "anything"},
		{"s3:Get*Acl", "s3:GetBucketAcl"},
		{"s3:GetObject", "*Object"},
		{"roles/storage.objectViewer", "roles/storage.*"},
		{"roles/storage.*", "roles/storage.objectViewer"},
		{"roles/*/viewer", "roles/a/b/viewer"},
	}
	for _, c := range yes {
		if !permMatches(c[0], c[1]) {
			t.Errorf("permMatches(%q, %q) = false", c[0], c[1])
		}
	}
	no := [][2]string{
		{"s3:GetObject", "s3:Get"}, // no substring fallback
		{"s3:GetObject", "GetObject"},
		{"s3:*", "ec2:Describe"},
		{"s3:Get*Acl", "s3:GetObject"},
		{"roles/storage.objectViewer", "roles/compute.*"},
		{"roles/a/b", "roles/a.b"}, // no path.Match semantics
	}
	for _, c := range no {
		if permMatches(c[0], c[1]) {
			t.Errorf("permMatches(%q, %q) = true", c[0], c[1])
		}
	}
}

func TestWhoHas(t *testing.T) {
	a := newApp(t)
	for _, n := range []string{"b2", "b1", "b3"} {
		if _, err := a.CreateAgent(CreateAgentOpts{Name: n, Runtime: model.Runtime{Type: "none"}}); err != nil {
			t.Fatal(err)
		}
	}
	for r, perms := range map[string][]any{"zr": {"read"}, "ar": {"re*"}, "wr": {"write"}} {
		if _, err := a.CreateRole(r, "fake", "", map[string]any{"perms": perms}); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range [][2]string{{"b2", "zr"}, {"b1", "zr"}, {"b3", "wr"}} {
		if _, err := a.Bind(p[0], p[1], ""); err != nil {
			t.Fatal(err)
		}
	}
	got, err := a.WhoHas("read", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Role != "ar" || got[1].Role != "zr" {
		t.Fatalf("holders = %+v", got)
	}
	if got[0].Matched[0] != "re*" || len(got[0].Agents) != 0 {
		t.Errorf("ar = %+v", got[0])
	}
	if ag := got[1].Agents; len(ag) != 2 || ag[0].Name != "b1" || ag[1].Name != "b2" {
		t.Errorf("zr agents = %+v", ag)
	}
	if got, _ := a.WhoHas("ead", ""); len(got) != 0 {
		t.Errorf("substring matched: %+v", got)
	}
	soon := time.Now().Add(time.Hour)
	setExpiry(t, a, "b1", "zr", soon)
	got, _ = a.WhoHas("read", "")
	if b1 := got[1].Agents[0]; b1.Name != "b1" || b1.Expired || !strings.HasPrefix(b1.Expiry, "expires in ") {
		t.Errorf("b1 = %+v", b1)
	}
	setExpiry(t, a, "b1", "zr", time.Now().Add(-time.Minute))
	got, _ = a.WhoHas("read", "")
	if b1 := got[1].Agents[0]; !b1.Expired || b1.Expiry != "EXPIRED" {
		t.Errorf("b1 = %+v", b1)
	}
	if got, _ := a.WhoHas("write", "fake"); len(got) != 1 || got[0].Role != "wr" {
		t.Errorf("write = %+v", got)
	}
	if _, err := a.WhoHas("", ""); err == nil {
		t.Error("empty query accepted")
	}
	if _, err := a.WhoHas("read", "nope"); err == nil {
		t.Error("unknown module accepted")
	}
}

// noRefsModule can't list permissions, so its roles are reported as skipped.
type noRefsModule struct{ fakeModule }

func (*noRefsModule) Info() module.Info { return module.Info{Name: "norefs"} }
func (*noRefsModule) RolePermissions()  {} // hides the embedded PermissionRefs method

func init() { module.Register(&noRefsModule{}) }

func TestWhoHasSkipsModulesWithoutPermissionRefs(t *testing.T) {
	a := newApp(t)
	if _, err := a.CreateRole("nr", "norefs", "", map[string]any{"perms": []any{"read"}}); err != nil {
		t.Fatal(err)
	}
	got, err := a.WhoHas("read", "")
	if err != nil || len(got) != 1 || got[0].Role != "nr" || !strings.Contains(got[0].Error, "norefs can't list its permissions") || len(got[0].Matched) != 0 {
		t.Fatalf("got %+v, %v", got, err)
	}
	// The module filter leaves other modules' roles (and their errors) out.
	if got, _ := a.WhoHas("read", "fake"); len(got) != 0 {
		t.Fatalf("filtered = %+v", got)
	}
}
