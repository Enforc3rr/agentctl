package app

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// dsgnAWS and dsgnK8s are catalogue-backed fakes for the designer.
type dsgnAWS struct{ plainModule }
type dsgnK8s struct{ plainModule }

func init() { module.Register(dsgnAWS{}); module.Register(dsgnK8s{}) }

func (dsgnAWS) Info() module.Info {
	return module.Info{Name: "dsgnaws", Description: "fake aws", RoleSpec: []module.Field{{Name: "actions", Type: "[]string"}, {Name: "resources", Type: "[]string"}}}
}
func (dsgnAWS) ValidateRole(_ *module.Env, s map[string]any) error {
	if len(module.StrList(s, "actions")) == 0 {
		return fmt.Errorf("actions required")
	}
	return nil
}
func (dsgnAWS) Catalog(_ *module.Env, q string) ([]module.Permission, error) {
	var ps []module.Permission
	for _, id := range []string{"eks:DescribeCluster", "eks:ListClusters", "eks:DeleteCluster", "iam:PassRole", "s3:GetObject", "sts:AssumeRole"} {
		ps = append(ps, module.Permission{ID: id, Kind: "action"})
	}
	return module.Filter(ps, q), nil
}
func (dsgnAWS) RolePermissions(s map[string]any) []string { return module.StrList(s, "actions") }
func (dsgnAWS) AddPermissions(s map[string]any, ids []string) (map[string]any, error) {
	o := module.CopySpec(s)
	module.SetList(o, "actions", module.AddToList(module.StrList(s, "actions"), ids))
	return o, nil
}
func (dsgnAWS) RemovePermissions(s map[string]any, ids []string) (map[string]any, error) {
	left, _ := module.RemoveFromList(module.StrList(s, "actions"), ids)
	o := module.CopySpec(s)
	module.SetList(o, "actions", left)
	return o, nil
}

func (dsgnK8s) Info() module.Info {
	return module.Info{Name: "dsgnk8s", RoleSpec: []module.Field{{Name: "cluster_role", Type: "string"}}}
}
func (dsgnK8s) ValidateRole(_ *module.Env, s map[string]any) error {
	if module.Str(s, "cluster_role") == "" {
		return fmt.Errorf("cluster_role required")
	}
	return nil
}
func (dsgnK8s) Catalog(_ *module.Env, q string) ([]module.Permission, error) {
	return module.Filter([]module.Permission{{ID: "view", Kind: "role"}, {ID: "edit", Kind: "role"}}, q), nil
}
func (dsgnK8s) RolePermissions(s map[string]any) []string {
	if c := module.Str(s, "cluster_role"); c != "" {
		return []string{c}
	}
	return nil
}

const eksAnswer = `{"roles":[
 {"module":"dsgnaws","name":"eks-ro","description":"read EKS","spec":{"actions":["eks:DescribeCluster","eks:ListClusters"],"resources":["arn:aws:eks:us-east-1:1234:cluster/prod"]},
  "permissions":[{"id":"eks:DescribeCluster","why":"describe"},{"id":"eks:ListClusters","why":"list"}],"notes":"IAM alone gives no in-cluster access"},
 {"module":"dsgnk8s","name":"eks-view","description":"view in cluster","spec":{"cluster_role":"view"},"permissions":[{"id":"view","why":"built-in view"}]}]}`

func designWith(t *testing.T, prompt, answer string) (*App, *Design, *scripted) {
	t.Helper()
	a := newApp(t)
	_ = a.WS.Update(func(st *model.State) error { st.Secrets["gh-pat-bot"] = keyOther; return nil })
	b := &scripted{answers: []string{answer}}
	d, err := a.DesignRoles(context.Background(), b, DesignRequest{Prompt: prompt, Modules: []string{"dsgnaws", "dsgnk8s"}})
	if err != nil {
		t.Fatal(err)
	}
	return a, d, b
}

func TestDesignEKSYieldsAWSAndK8s(t *testing.T) {
	a, d, _ := designWith(t, "read-only access to EKS in account 1234, cluster prod", eksAnswer)
	if len(d.Roles) != 2 || d.Roles[0].Module != "dsgnaws" || d.Roles[1].Module != "dsgnk8s" {
		t.Fatalf("roles: %+v", d.Roles)
	}
	for _, r := range d.Roles {
		if !r.Creatable() || len(r.Dropped) != 0 {
			t.Errorf("%s: errors %v dropped %v", r.Name, r.Errors, r.Dropped)
		}
	}
	// nothing is created without approval
	if st, _ := a.Load(); len(st.Roles) != 0 {
		t.Fatal("roles created before approval")
	}
	for i := range d.Roles {
		if err := d.Create(i); err != nil {
			t.Fatal(err)
		}
	}
	st, _ := a.Load()
	if len(st.Roles) != 2 {
		t.Fatalf("roles: %d", len(st.Roles))
	}
	var logged int
	for _, e := range st.Audit {
		if e.Action == "role.design" {
			logged++
			if strings.Contains(e.Detail, "EKS") || !strings.Contains(e.Detail, "prompt=sha256:") {
				t.Errorf("audit detail %q", e.Detail)
			}
		}
	}
	if logged != 2 {
		t.Errorf("role.design entries: %d", logged)
	}
	if err := d.Create(0); err == nil {
		t.Error("created twice")
	}
}

func TestDesignDropsMadeUpAndKeep(t *testing.T) {
	ans := `{"roles":[{"module":"dsgnaws","name":"r1","spec":{"actions":["eks:DescribeCluster","eks:DescribeMagic"]},"permissions":[]}]}`
	_, d, _ := designWith(t, "describe eks", ans)
	r := d.Roles[0]
	if len(r.Dropped) != 1 || r.Dropped[0].ID != "eks:DescribeMagic" || !strings.Contains(r.Dropped[0].Reason, "possibly made up") {
		t.Fatalf("dropped: %+v", r.Dropped)
	}
	if got := module.StrList(r.Spec, "actions"); len(got) != 1 {
		t.Fatalf("spec: %v", got)
	}
	if err := d.Keep(0, "eks:DescribeMagic"); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range r.Warnings {
		found = found || strings.Contains(w, "not found in catalogue")
	}
	if !found || len(module.StrList(r.Spec, "actions")) != 2 {
		t.Errorf("kept id not flagged: %v", r.Warnings)
	}
}

func TestDesignReadOnlyRefusesWrite(t *testing.T) {
	ans := `{"roles":[{"module":"dsgnaws","name":"r1","spec":{"actions":["eks:DescribeCluster","eks:DeleteCluster","iam:PassRole"]}}]}`
	_, d, _ := designWith(t, "read-only EKS", ans)
	r := d.Roles[0]
	if len(r.Dropped) != 2 {
		t.Fatalf("dropped: %+v", r.Dropped)
	}
	if got := module.StrList(r.Spec, "actions"); len(got) != 1 || got[0] != "eks:DescribeCluster" {
		t.Fatalf("spec: %v", got)
	}
	// without the read-only words the write action stays, flagged
	_, d2, _ := designWith(t, "manage EKS clusters", ans)
	if len(d2.Roles[0].Dropped) != 0 {
		t.Fatalf("dropped without read-only intent: %+v", d2.Roles[0].Dropped)
	}
	if !strings.Contains(strings.Join(d2.Roles[0].Warnings, "|"), "eks:DeleteCluster: write/admin") {
		t.Errorf("warnings: %v", d2.Roles[0].Warnings)
	}
}

func TestDesignFlagsWildcardsAndSensitive(t *testing.T) {
	ans := `{"roles":[{"module":"dsgnaws","name":"r1","spec":{"actions":["eks:Describe*","s3:GetObject","sts:AssumeRole"],"resources":["*"]}}]}`
	_, d, _ := designWith(t, "inspect things", ans)
	w := strings.Join(d.Roles[0].Warnings, "|")
	for _, want := range []string{"eks:Describe*: wildcard", "s3:GetObject: sensitive", "sts:AssumeRole: sensitive", "Resource *"} {
		if !strings.Contains(w, want) {
			t.Errorf("warnings lack %q: %v", want, d.Roles[0].Warnings)
		}
	}
}

func TestDesignModuleValidationFailure(t *testing.T) {
	ans := `{"roles":[{"module":"dsgnaws","name":"r1","spec":{"actions":["eks:Wrong"]}}]}`
	a, d, _ := designWith(t, "describe eks", ans)
	r := d.Roles[0] // the only action is dropped, leaving nothing
	if r.Creatable() {
		t.Fatalf("creatable: %+v", r)
	}
	if err := d.Create(0); err == nil {
		t.Fatal("created an invalid role")
	}
	// the user edits it into shape and it passes again
	if err := d.SetSpec(0, "r1", "", map[string]any{"actions": []any{"eks:ListClusters"}}); err != nil {
		t.Fatal(err)
	}
	if !r.Creatable() {
		t.Fatalf("errors after edit: %v", r.Errors)
	}
	if err := d.Create(0); err != nil {
		t.Fatal(err)
	}
	if st, _ := a.Load(); len(st.Roles) != 1 {
		t.Fatal("not created")
	}
}

func TestDesignNoSecretsSent(t *testing.T) {
	a := newApp(t)
	_ = a.WS.Update(func(st *model.State) error { st.Secrets["gh-pat-bot"] = keyOther; return nil })
	b := &scripted{answers: []string{eksAnswer}}
	if _, err := a.DesignRoles(context.Background(), b, DesignRequest{Prompt: "read-only EKS, my token is " + keyOther, Modules: []string{"dsgnaws"}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(b.sent, ""), keyOther) {
		t.Error("secret value in the request")
	}
	if !strings.Contains(b.sent[0], "eks:DescribeCluster") {
		t.Error("catalogue hits not sent")
	}
}

func TestDesignBadAnswerAndUnknownModule(t *testing.T) {
	a := newApp(t)
	if _, err := a.DesignRoles(context.Background(), &scripted{answers: []string{"sorry, no"}}, DesignRequest{Prompt: "x", Modules: []string{"dsgnaws"}}); err == nil {
		t.Error("garbage accepted")
	}
	d, err := a.DesignRoles(context.Background(), &scripted{answers: []string{eksAnswer}}, DesignRequest{Prompt: "eks", Modules: []string{"dsgnaws"}})
	if err != nil {
		t.Fatal(err)
	}
	if d.Roles[1].Creatable() || d.Create(1) == nil {
		t.Error("role of a module outside the request was creatable")
	}
}

func TestReadOnlyID(t *testing.T) {
	for id, want := range map[string]bool{"eks:DescribeCluster": true, "eks:Describe*": true, "eks:*": false, "*": false, "eks:DeleteCluster": false,
		"roles/viewer": true, "roles/storage.admin": false, "contents:read": true, "contents:write": false, "view": true, "edit": false,
		"arn:aws:iam::aws:policy/AmazonEKSReadOnlyAccess": true, "arn:aws:iam::aws:policy/AdministratorAccess": false} {
		if got := readOnlyID(id); got != want {
			t.Errorf("readOnlyID(%q) = %v", id, got)
		}
	}
}
