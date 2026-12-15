package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// dsgnAWS and dsgnK8s are catalogue-backed fakes for the designer.
type dsgnAWS struct{ plainModule }
type dsgnK8s struct{ plainModule }

func init() { module.Register(dsgnAWS{}); module.Register(dsgnK8s{}) }

func (dsgnAWS) Info() module.Info {
	return module.Info{Name: "dsgnaws", Description: "fake aws", RoleSpec: []module.Field{{Name: "actions", Type: "[]string"}, {Name: "resources", Type: "[]string"}, {Name: "statements", Type: "list"}}}
}
func (dsgnAWS) ValidateRole(_ *module.Env, s map[string]any) error {
	if len(module.StrList(s, "actions")) == 0 && len(module.Maps(s, "statements")) == 0 {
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
	return module.Info{Name: "dsgnk8s", RoleSpec: []module.Field{{Name: "cluster_role", Type: "string"}, {Name: "namespace", Type: "string"}, {Name: "rules", Type: "[]map"}}}
}
func (dsgnK8s) ValidateRole(_ *module.Env, s map[string]any) error {
	if module.Str(s, "cluster_role") == "" && len(module.Maps(s, "rules")) == 0 {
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

// dsgnBad has a catalogue that fails, hangs or is empty.
type dsgnBad struct{ plainModule }

var (
	dsgnBadMu   sync.Mutex
	dsgnBadMode string
)

func setBadMode(m string) { dsgnBadMu.Lock(); dsgnBadMode = m; dsgnBadMu.Unlock() }

func init() { module.Register(dsgnBad{}) }

func (dsgnBad) Info() module.Info {
	return module.Info{Name: "dsgnbad", RoleSpec: []module.Field{{Name: "actions", Type: "[]string"}}}
}
func (dsgnBad) ValidateRole(*module.Env, map[string]any) error { return nil }
func (dsgnBad) RolePermissions(s map[string]any) []string      { return module.StrList(s, "actions") }
func (dsgnBad) Catalog(*module.Env, string) ([]module.Permission, error) {
	dsgnBadMu.Lock()
	mode := dsgnBadMode
	dsgnBadMu.Unlock()
	switch mode {
	case "error":
		return nil, errors.New("no AWS credentials")
	case "hang":
		time.Sleep(2 * time.Second)
	}
	return nil, nil
}

const eksAnswer = `{"roles":[
 {"module":"dsgnaws","name":"eks-ro","description":"read EKS","spec":{"actions":["eks:DescribeCluster","eks:ListClusters"],"resources":["arn:aws:eks:us-east-1:1234:cluster/prod"]},
  "permissions":[{"id":"eks:DescribeCluster","why":"describe"},{"id":"eks:ListClusters","why":"list"}],"notes":"IAM alone gives no in-cluster access"},
 {"module":"dsgnk8s","name":"eks-view","description":"view in cluster","spec":{"cluster_role":"view"},"permissions":[{"id":"view","why":"built-in view"}]}]}`

func one(module, spec string) string {
	return `{"roles":[{"module":"` + module + `","name":"r1","spec":` + spec + `}]}`
}

func designReq(t *testing.T, prompt, answer string, mods ...string) (*App, *Design, *scripted) {
	t.Helper()
	a := newApp(t)
	_ = a.WS.Update(func(st *model.State) error { st.Secrets["gh-pat-bot"] = keyOther; return nil })
	b := &scripted{answers: []string{answer}}
	if len(mods) == 0 {
		mods = []string{"dsgnaws", "dsgnk8s"}
	}
	d, err := a.DesignRoles(context.Background(), b, DesignRequest{Prompt: prompt, Modules: mods})
	if err != nil {
		t.Fatal(err)
	}
	return a, d, b
}

func hasErr(r *DesignRole, sub string) bool {
	for _, e := range r.Errors {
		if strings.Contains(e, sub) {
			return true
		}
	}
	return false
}

func hasWarn(r *DesignRole, sub string) bool {
	for _, e := range r.Warnings {
		if strings.Contains(e, sub) {
			return true
		}
	}
	return false
}

func roleCount(t *testing.T, a *App) int {
	st, _ := a.Load()
	return len(st.Roles)
}

func TestDesignEKSYieldsAWSAndK8s(t *testing.T) {
	a, d, _ := designReq(t, "read-only access to EKS in account 1234, cluster prod", eksAnswer)
	if len(d.Roles) != 2 || d.Roles[0].Module != "dsgnaws" || d.Roles[1].Module != "dsgnk8s" {
		t.Fatalf("roles: %+v", d.Roles)
	}
	for _, r := range d.Roles {
		if !r.Creatable() || len(r.Dropped) != 0 || len(r.Warnings) != 0 {
			t.Errorf("%s: errors %v dropped %v warnings %v", r.Name, r.Errors, r.Dropped, r.Warnings)
		}
	}
	if roleCount(t, a) != 0 {
		t.Fatal("roles created before approval")
	}
	for i := range d.Roles {
		if err := d.Create(i, false); err != nil {
			t.Fatal(err)
		}
	}
	st, _ := a.Load()
	if len(st.Roles) != 2 {
		t.Fatalf("roles: %d", len(st.Roles))
	}
	logged := 0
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
	if err := d.Create(0, false); err == nil {
		t.Error("created twice")
	}
}

func TestDesignDropsMadeUpAndEditCannotBringItBack(t *testing.T) {
	a, d, _ := designReq(t, "describe eks", one("dsgnaws", `{"actions":["eks:DescribeCluster","eks:DescribeMagic"]}`))
	r := d.Roles[0]
	if len(r.Dropped) != 1 || r.Dropped[0].ID != "eks:DescribeMagic" || !strings.Contains(r.Dropped[0].Reason, "possibly made up") {
		t.Fatalf("dropped: %+v", r.Dropped)
	}
	if got := module.StrList(r.Spec, "actions"); len(got) != 1 {
		t.Fatalf("spec: %v", got)
	}
	// the user edits the made-up id back in: it is an error, not a warning
	if err := d.SetSpec(0, "r1", "", map[string]any{"actions": []any{"eks:DescribeCluster", "eks:DescribeMagic"}}); err != nil {
		t.Fatal(err)
	}
	if r.Creatable() || !hasErr(r, "possibly made up") || !hasErr(r, "agentctl role create") {
		t.Fatalf("edit accepted a made-up id: %v", r.Errors)
	}
	if err := d.Create(0, true); err == nil || roleCount(t, a) != 0 {
		t.Fatal("created a role with a made-up id")
	}
}

func TestDesignReadOnlyRefusesWriteAndCredentials(t *testing.T) {
	ans := one("dsgnaws", `{"actions":["eks:DescribeCluster","eks:DeleteCluster","iam:PassRole","sts:AssumeRole"]}`)
	_, d, _ := designReq(t, "read-only EKS", ans)
	r := d.Roles[0]
	if len(r.Dropped) != 3 {
		t.Fatalf("dropped: %+v", r.Dropped)
	}
	if got := module.StrList(r.Spec, "actions"); len(got) != 1 || got[0] != "eks:DescribeCluster" {
		t.Fatalf("spec: %v", got)
	}
	_, d2, _ := designReq(t, "manage EKS clusters", ans)
	if len(d2.Roles[0].Dropped) != 0 || !hasWarn(d2.Roles[0], "eks:DeleteCluster: write/admin") {
		t.Fatalf("without read-only: dropped %+v warnings %v", d2.Roles[0].Dropped, d2.Roles[0].Warnings)
	}
}

func TestDesignEditKeepsRefusals(t *testing.T) {
	a, d, _ := designReq(t, "read-only EKS", eksAnswer)
	for _, bad := range [][]any{{"eks:DeleteCluster"}, {"eks:*"}, {"*"}, {"iam:PassRole"}, {"eks:ListClusters", " eks:DeleteCluster"}, {"EKS:deletecluster"}} {
		if err := d.SetSpec(0, "eks-ro", "", map[string]any{"actions": bad}); err != nil {
			t.Fatal(err)
		}
		r := d.Roles[0]
		if r.Creatable() {
			t.Errorf("edit %v is creatable (warnings %v)", bad, r.Warnings)
		}
		if d.Create(0, true) == nil {
			t.Errorf("edit %v created", bad)
		}
	}
	if roleCount(t, a) != 0 {
		t.Fatal("a refused edit was created")
	}
	if !hasErr(d.Roles[0], "agentctl role create") {
		t.Errorf("no hint: %v", d.Roles[0].Errors)
	}
	// turning read-only off explicitly lets the same edit through, with warnings to accept
	d.SetReadOnly(false)
	_ = d.SetSpec(0, "eks-ro", "", map[string]any{"actions": []any{"eks:DeleteCluster"}})
	if !d.Roles[0].Creatable() || d.Create(0, false) == nil {
		t.Errorf("explicit non-read-only: %v / needs accept", d.Roles[0].Errors)
	}
}

func TestDesignStatements(t *testing.T) {
	cases := map[string]string{
		`{"statements":[{"Effect":"Allow","NotAction":"iam:*","Resource":"arn:aws:s3:::b"}]}`:                      `key "NotAction" is not allowed`,
		`{"statements":[{"Effect":"Allow","Action":"eks:ListClusters","NotResource":"*","Resource":"x"}]}`:         `key "NotResource" is not allowed`,
		`{"statements":[{"Effect":"Allow","Action":"eks:ListClusters","Principal":"*","Resource":"x"}]}`:           `key "Principal" is not allowed`,
		`{"statements":[{"Effect":"Allow","Action":"eks:ListClusters","NotPrincipal":"x","Resource":"x"}]}`:        `key "NotPrincipal" is not allowed`,
		`{"statements":[{"Effect":"Deny","Action":"eks:ListClusters","Resource":"x"}]}`:                            `only Effect "Allow"`,
		`{"statements":[{"Effect":"Allow","Action":"eks:Magic","Resource":"x"}]}`:                                  "possibly made up",
		`{"statements":[{"Effect":"Allow","Action":["eks:ListClusters","eks:DeleteCluster"],"Resource":"arn:x"}]}`: "refused for a read-only request",
		`{"statements":[{"Effect":"Allow","Action":"*","Resource":"arn:x"}]}`:                                      "refused for a read-only request",
		`{"statements":[{"Effect":"Allow","Action":"eks:ListClusters"}]}`:                                          "no Resource",
		`{"statements":[{"effect":"allow","action":"eks:ListClusters","resource":"arn:x"}],"bogus":1}`:             "unknown spec key",
	}
	for spec, want := range cases {
		_, d, _ := designReq(t, "read-only eks", one("dsgnaws", spec))
		r := d.Roles[0]
		if r.Creatable() || !hasErr(r, want) {
			t.Errorf("%s: want error %q, got %v (creatable %v)", spec, want, r.Errors, r.Creatable())
		}
	}
	// a clean statement passes and Resource * is a warning
	_, d, _ := designReq(t, "read-only eks", one("dsgnaws", `{"statements":[{"Effect":"Allow","Action":["eks:ListClusters"],"Resource":"*"}]}`))
	r := d.Roles[0]
	if !r.Creatable() || !hasWarn(r, "Resource *") || len(r.Permissions) != 1 {
		t.Fatalf("errors %v warnings %v perms %v", r.Errors, r.Warnings, r.Permissions)
	}
	if !strings.Contains(r.SpecYAML(), "statements") || !strings.Contains(r.SpecYAML(), "eks:ListClusters") {
		t.Error("statements not shown in full")
	}
	if d.Create(0, false) == nil {
		t.Error("created with an unaccepted warning")
	}
}

func TestDesignKubernetesRules(t *testing.T) {
	rule := func(r string) string { return one("dsgnk8s", `{"namespace":"default","rules":[`+r+`]}`) }
	for _, c := range []struct{ rule, want string }{
		{`{"apiGroups":[""],"resources":["pods"],"verbs":["*"]}`, `verb "*" is refused`},
		{`{"apiGroups":[""],"resources":["pods"],"verbs":["get","create"]}`, `verb "create" is refused`},
		{`{"apiGroups":[""],"resources":["pods"],"verbs":["escalate"]}`, "refused"},
		{`{"apiGroups":[""],"resources":["pods"],"verbs":["impersonate"]}`, "refused"},
		{`{"apiGroups":[""],"resources":["pods"],"verbs":["DELETECOLLECTION"]}`, "refused"},
		{`{"apiGroups":[""],"resources":["pods"]}`, "has no verbs"},
	} {
		_, d, _ := designReq(t, "read-only pods", rule(c.rule))
		if r := d.Roles[0]; r.Creatable() || !hasErr(r, c.want) {
			t.Errorf("%s: %v", c.rule, r.Errors)
		}
	}
	for _, c := range []struct{ rule, want string }{
		{`{"apiGroups":[""],"resources":["secrets"],"verbs":["get"]}`, "secrets"},
		{`{"apiGroups":[""],"resources":["pods"],"resourceNames":["a"],"verbs":["get"]}`, "resourceNames"},
		{`{"apiGroups":["*"],"resources":["pods"],"verbs":["get"]}`, "apiGroups *"},
		{`{"nonResourceURLs":["/healthz"],"verbs":["get"]}`, "nonResourceURLs"},
	} {
		_, d, _ := designReq(t, "read-only pods", rule(c.rule))
		r := d.Roles[0]
		if !r.Creatable() || !hasWarn(r, c.want) {
			t.Errorf("%s: errors %v warnings %v", c.rule, r.Errors, r.Warnings)
		}
		if d.Create(0, false) == nil {
			t.Errorf("%s: created without accepting warnings", c.rule)
		}
	}
	// outside read-only a write verb is allowed with a warning
	_, d, _ := designReq(t, "let it manage pods", rule(`{"apiGroups":[""],"resources":["pods"],"verbs":["get","delete"]}`))
	if r := d.Roles[0]; !r.Creatable() || !hasWarn(r, "delete") {
		t.Errorf("errors %v warnings %v", r.Errors, r.Warnings)
	}
	// an edit cannot add a write verb to a read-only role
	_, d, _ = designReq(t, "read-only pods", rule(`{"apiGroups":[""],"resources":["pods"],"verbs":["get"]}`))
	_ = d.SetSpec(0, "r1", "", map[string]any{"namespace": "default", "rules": []any{map[string]any{"resources": []any{"pods"}, "verbs": []any{"*"}}}})
	if d.Roles[0].Creatable() || d.Create(0, true) == nil {
		t.Error("edit added the * verb")
	}
}

func TestDesignCatalogueFailsClosed(t *testing.T) {
	old := designCatalogTimeout
	designCatalogTimeout = 100 * time.Millisecond
	t.Cleanup(func() { designCatalogTimeout = old; setBadMode("") })
	for _, mode := range []string{"error", "hang", "empty"} {
		setBadMode(mode)
		a, d, _ := designReq(t, "read-only things", one("dsgnbad", `{"actions":["anything:Read"]}`), "dsgnbad")
		r := d.Roles[0]
		if r.Creatable() || !hasErr(r, "catalogue") {
			t.Errorf("%s: creatable %v errors %v", mode, r.Creatable(), r.Errors)
		}
		if len(module.StrList(r.Spec, "actions")) != 1 {
			t.Errorf("%s: spec changed: %v", mode, r.Spec)
		}
		if d.Create(0, true) == nil || roleCount(t, a) != 0 {
			t.Errorf("%s: created without a catalogue", mode)
		}
		if mode == "error" && !strings.Contains(strings.Join(r.Errors, ""), "no AWS credentials") {
			t.Errorf("reason missing: %v", r.Errors)
		}
	}
	// a module with no permission ids cannot be checked either
	_, d, _ := designReq(t, "read-only things", one("plain", `{}`), "plain")
	if d.Roles[0].Creatable() || !hasErr(d.Roles[0], "cannot be checked") {
		t.Errorf("plain module: %v", d.Roles[0].Errors)
	}
}

func TestDesignModuleValidationFailure(t *testing.T) {
	a, d, _ := designReq(t, "describe eks", one("dsgnaws", `{"actions":["eks:Wrong"]}`))
	r := d.Roles[0]
	if r.Creatable() || d.Create(0, true) == nil {
		t.Fatalf("creatable: %+v", r)
	}
	if err := d.SetSpec(0, "r1", "", map[string]any{"actions": []any{"eks:ListClusters"}, "resources": []any{"arn:aws:eks:::cluster/p"}}); err != nil {
		t.Fatal(err)
	}
	if !r.Creatable() {
		t.Fatalf("errors after edit: %v", r.Errors)
	}
	if err := d.Create(0, false); err != nil || roleCount(t, a) != 1 {
		t.Fatal("not created", err)
	}
}

func TestDesignWarningsNeedAccept(t *testing.T) {
	a, d, _ := designReq(t, "inspect things", one("dsgnaws", `{"actions":["eks:Describe*","s3:GetObject","sts:AssumeRole"],"resources":["*"]}`))
	w := strings.Join(d.Roles[0].Warnings, "|")
	for _, want := range []string{"eks:Describe*: wildcard", "s3:GetObject: sensitive", "sts:AssumeRole: sensitive", "Resource *"} {
		if !strings.Contains(w, want) {
			t.Errorf("warnings lack %q: %v", want, d.Roles[0].Warnings)
		}
	}
	if err := d.Create(0, false); !errors.Is(err, ErrNeedsAccept) || roleCount(t, a) != 0 {
		t.Fatalf("created without accepting: %v", err)
	}
	if err := d.Create(0, true); err != nil || roleCount(t, a) != 1 {
		t.Fatal(err)
	}
}

func TestDesignReadOnlySetting(t *testing.T) {
	for p, want := range map[string]bool{"read-only EKS": true, "readonly eks": true, "I need read access to eks": true, "just look at the pods": true,
		"it can't change anything": true, "manage eks": false} {
		if DetectReadOnly(p) != want {
			t.Errorf("DetectReadOnly(%q) != %v", p, want)
		}
	}
	a := newApp(t)
	model := `{"read_only":true,"roles":[{"module":"dsgnaws","name":"r1","spec":{"actions":["eks:DeleteCluster"]}}]}`
	// not explicit: the model's declaration makes it stricter
	d, _ := a.DesignRoles(context.Background(), &scripted{answers: []string{model}}, DesignRequest{Prompt: "manage eks", Modules: []string{"dsgnaws"}})
	if !d.ReadOnly || d.Roles[0].Creatable() {
		t.Error("model's read_only ignored")
	}
	// explicit no wins, and Preview says so
	d, _ = a.DesignRoles(context.Background(), &scripted{answers: []string{model}}, DesignRequest{Prompt: "read-only eks", Modules: []string{"dsgnaws"}, ReadOnlyExplicit: true})
	if d.ReadOnly || !d.Roles[0].Creatable() {
		t.Error("explicit setting not honoured")
	}
	_, user := d.Preview()
	if !strings.Contains(user, "Read-only: no") {
		t.Errorf("preview: %s", user)
	}
}

func TestDesignPreviewIsWhatIsSent(t *testing.T) {
	a := newApp(t)
	_ = a.WS.Update(func(st *model.State) error { st.Secrets["gh-pat-bot"] = keyOther; return nil })
	d, err := a.PrepareDesign(context.Background(), DesignRequest{Prompt: "read-only EKS, my token is " + keyOther, Modules: []string{"dsgnaws"}})
	if err != nil {
		t.Fatal(err)
	}
	system, user := d.Preview()
	b := &scripted{answers: []string{eksAnswer}}
	if err := d.Ask(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	if b.sent[0] != system+"\n"+user {
		t.Error("what was sent differs from the preview")
	}
	if strings.Contains(b.sent[0], keyOther) || !strings.Contains(b.sent[0], "eks:DescribeCluster") {
		t.Error("secret sent or catalogue hits missing")
	}
}

func TestDesignRevalidatesAtCreate(t *testing.T) {
	a, d, _ := designReq(t, "read-only eks", one("dsgnaws", `{"actions":["eks:ListClusters"],"resources":["arn:x"]}`))
	d.With(func(rs []*DesignRole) { rs[0].Spec["actions"] = []any{"eks:DeleteCluster"} }) // changed after it was shown
	if err := d.Create(0, true); err == nil || roleCount(t, a) != 0 {
		t.Fatal("created something that was not what was checked")
	}
}

func TestDesignConcurrentCreateAndEdit(t *testing.T) {
	_, d, _ := designReq(t, "read-only eks", eksAnswer)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = d.SetSpec(0, "eks-ro", "", map[string]any{"actions": []any{"eks:ListClusters"}, "resources": []any{"arn:x"}})
		}()
		go func() {
			defer wg.Done()
			_ = d.Create(0, true)
			d.With(func(rs []*DesignRole) { _ = rs[0].Creatable() })
		}()
	}
	wg.Wait()
}

func TestDesignBackendAutoNeedsModel(t *testing.T) {
	a := newApp(t)
	t.Setenv("PATH", t.TempDir()) // no claude
	_ = a.WS.Update(func(st *model.State) error {
		st.Secrets[model.ProviderSecret("openai")] = "sk-openai-abcdefghijkl"
		st.Secrets[model.ProviderSecret("openrouter")] = "sk-or-abcdefghijkl"
		return nil
	})
	st, _ := a.Load()
	if _, err := DesignBackend(AssistBackendOpts{}, st); err == nil {
		t.Fatal("auto picked a provider that has no model")
	}
	be, err := DesignBackend(AssistBackendOpts{Model: "m"}, st)
	if err != nil || be.Name() != "openrouter" {
		t.Fatalf("%v %v", be, err)
	}
}

func TestClassify(t *testing.T) {
	for id, want := range map[string]accessClass{
		"eks:DescribeCluster": classRead, "eks:Describe*": classRead, " EKS:listclusters ": classRead, "eks:ListNodegroups": classRead,
		"eks:*": classWrite, "*": classWrite, "*:Get*": classWrite, "s3:Get*": classWrite, "eks:DeleteCluster": classWrite, "ec2:RunInstances": classWrite,
		"s3:GetObject": classData, "s3:GetObjectVersion": classData, "ssm:GetParameter": classData, "ssm:GetParametersByPath": classData,
		"secretsmanager:GetSecretValue": classData, "kms:Decrypt": classData, "dynamodb:Scan": classData, "logs:GetLogEvents": classData,
		"sts:GetSessionToken": classCredential, "redshift:GetClusterCredentials": classCredential, "sso:GetRoleCredentials": classCredential, "lightsail:GetInstanceAccessDetails": classCredential,
		"xyz:GetDBPassword": classCredential, "foo:CreateAuthToken": classCredential, "rds:GenerateDBAuthToken": classCredential, "eks:GetToken": classCredential, "codeartifact:GetAuthorizationToken": classCredential,
		"eks:Describe?luster": classWrite, "eks:Lis?Clusters": classWrite, "e?s:ListClusters": classWrite, "sts:GetFederationToken": classCredential, "sts:AssumeRole": classCredential, "sts:AssumeRoleWithWebIdentity": classCredential,
		"ecr:GetAuthorizationToken": classCredential, "ec2:GetPasswordData": classCredential, "iam:PassRole": classCredential, "eks:AccessKubernetesApi": classCredential,
		"roles/viewer": classData, "roles/storage.admin": classWrite, "contents:read": classRead, "contents:write": classWrite, "view": classRead, "edit": classWrite,
		"arn:aws:iam::aws:policy/AmazonEKSReadOnlyAccess": classData, "arn:aws:iam::aws:policy/AdministratorAccess": classWrite,
	} {
		if got, _ := classify(id, nil); got != want {
			t.Errorf("classify(%q) = %v, want %v", id, got, want)
		}
	}
	// the catalogue's access level wins for names the rules do not know
	perms := []module.Permission{{ID: "svc:Frobnicate", Description: "Read"}, {ID: "svc:ListThings", Description: "Write"}}
	if c, _ := classify("svc:Frobnicate", perms); c != classRead {
		t.Error("access level Read ignored")
	}
	if c, _ := classify("svc:ListThings", perms); c != classWrite {
		t.Error("access level Write ignored")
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
	if d.Roles[1].Creatable() || d.Create(1, true) == nil {
		t.Error("role of a module outside the request was creatable")
	}
}

func TestDesignCaseDuplicateKeysRefused(t *testing.T) {
	for _, c := range []struct{ mod, spec string }{
		{"dsgnaws", `{"statements":[{"Effect":"Allow","Action":"eks:ListClusters","action":"s3:*","Resource":"arn:x"}]}`},
		{"dsgnaws", `{"actions":["eks:ListClusters"],"Actions":["eks:DeleteCluster"],"resources":["arn:x"]}`},
		{"dsgnk8s", `{"namespace":"default","rules":[{"resources":["pods"],"verbs":["get"],"Verbs":["*"]}]}`},
		{"dsgnk8s", `{"namespace":"default","rules":[{"resources":["pods"],"verbs":["get"],"verbs ":["get"]}],"Rules":[]}`},
	} {
		_, d, _ := designReq(t, "read-only eks", one(c.mod, c.spec))
		r := d.Roles[0]
		if r.Creatable() || !hasErr(r, "differ only in case") {
			t.Errorf("%s: %v", c.spec, r.Errors)
		}
		if len(r.Errors) != 1 && len(r.Errors) != 2 {
			t.Errorf("checks ran before the duplicate-key refusal: %v", r.Errors)
		}
	}
	// the same through an edit, and a lowercase key is not read as the real one
	a, d, _ := designReq(t, "read-only eks", eksAnswer)
	_ = d.SetSpec(0, "eks-ro", "", map[string]any{"actions": []any{"eks:ListClusters"}, "resources": []any{"arn:x"}, "Actions": []any{"eks:DeleteCluster"}})
	if d.Roles[0].Creatable() || d.Create(0, true) == nil || roleCount(t, a) != 0 {
		t.Error("edit with duplicate keys created")
	}
	_, d, _ = designReq(t, "read-only eks", one("dsgnaws", `{"statements":[{"effect":"Allow","action":"s3:*","resource":"arn:x"}]}`))
	if d.Roles[0].Creatable() || !hasErr(d.Roles[0], "is not allowed") {
		t.Errorf("lowercase statement keys accepted: %v", d.Roles[0].Errors)
	}
	_, d, _ = designReq(t, "read-only pods", one("dsgnk8s", `{"namespace":"default","rules":[{"resources":["pods"],"Verbs":["get"]}]}`))
	if d.Roles[0].Creatable() {
		t.Error("rule key in the wrong case accepted")
	}
}

func TestDesignQuestionMarkWildcard(t *testing.T) {
	for _, id := range []string{"eks:Describe?luster", "eks:Lis?Clusters", "e?s:ListClusters", "eks:?"} {
		_, d, _ := designReq(t, "read-only eks", one("dsgnaws", `{"actions":["`+id+`","eks:ListClusters"],"resources":["arn:x"]}`))
		r := d.Roles[0]
		for _, p := range r.Permissions {
			if p.ID == id {
				t.Errorf("%s survived read-only: %v", id, r.Permissions)
			}
		}
		// outside read-only it is flagged as a wildcard (and not found in the catalogue)
		_, d2, _ := designReq(t, "manage eks", one("dsgnaws", `{"actions":["`+id+`"],"resources":["arn:x"]}`))
		if d2.Roles[0].Creatable() && !hasWarn(d2.Roles[0], "wildcard") {
			t.Errorf("%s: not flagged: %v", id, d2.Roles[0].Warnings)
		}
	}
	_, d, _ := designReq(t, "manage eks", one("dsgnaws", `{"actions":["eks:ListClusters"],"resources":["arn:aws:eks:?:1:cluster/p?","arn:ok"]}`))
	if !hasWarn(d.Roles[0], "Resource") {
		t.Errorf("? in a resource not flagged: %v", d.Roles[0].Warnings)
	}
}

func TestDesignKubernetesExecAndSecrets(t *testing.T) {
	for _, res := range []string{"*", "*/*", "pods/*", "pods/exec", "pods/attach", "pods/portforward", "nodes/proxy", "services/proxy", "serviceaccounts/token", "PODS/EXEC"} {
		_, d, _ := designReq(t, "read-only pods", one("dsgnk8s", `{"namespace":"default","rules":[{"apiGroups":[""],"resources":["`+res+`"],"verbs":["get"]}]}`))
		if r := d.Roles[0]; r.Creatable() || !hasErr(r, "refused for a read-only request") && !hasErr(r, "executes, proxies") {
			t.Errorf("%s: %v", res, r.Errors)
		}
		// outside read-only: a warning to accept, never silent
		_, d, _ = designReq(t, "manage pods", one("dsgnk8s", `{"namespace":"default","rules":[{"apiGroups":[""],"resources":["`+res+`"],"verbs":["get"]}]}`))
		if r := d.Roles[0]; !r.Creatable() || len(r.Warnings) == 0 || d.Create(0, false) == nil {
			t.Errorf("%s outside read-only: errors %v warnings %v", res, r.Errors, r.Warnings)
		}
	}
	_, d, _ := designReq(t, "read-only secrets", one("dsgnk8s", `{"namespace":"default","rules":[{"apiGroups":[""],"resources":["secrets"],"verbs":["get"]}]}`))
	r := d.Roles[0]
	if !r.Creatable() || !hasWarn(r, "secrets") || !errors.Is(d.Create(0, false), ErrNeedsAccept) {
		t.Errorf("secrets must need an explicit yes: %v %v", r.Errors, r.Warnings)
	}
}
