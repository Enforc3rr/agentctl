package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/fakes"
	"github.com/Enforc3rr/agentctl/internal/model"
	_ "github.com/Enforc3rr/agentctl/internal/modules/all"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

const (
	adminAWSKey    = "AKIAADMINOPERATOR"
	adminAWSSecret = "operator-aws-secret-do-not-leak"
	adminGCPToken  = "operator-gcp-admin-token"
	adminKubeToken = "operator-kube-admin-token"
)

// credsEnv is an operator workspace with every module pointed at a strict
// fake, two remote agents, and a control server answering "creds".
type credsEnv struct {
	a      *App
	sock   string
	sts    *fakes.STS
	gcp    *fakes.GCP
	gh     *fakes.GitHub
	tokens map[string]string // agent name -> control token
	now    time.Time
}

func newCredsEnv(t *testing.T) *credsEnv {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("uses a Unix socket")
	}
	a := remoteApp(t) // agent "rem"
	e := &credsEnv{a: a, tokens: map[string]string{}, now: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)}
	a.Clock = func() time.Time { return e.now }

	e.sts = fakes.NewSTS(adminAWSKey)
	e.sts.Now = a.Clock
	stsSrv := httptest.NewServer(e.sts)
	t.Cleanup(stsSrv.Close)
	t.Setenv("AWS_ACCESS_KEY_ID", adminAWSKey)
	t.Setenv("AWS_SECRET_ACCESS_KEY", adminAWSSecret)
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "none"))
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "none"))

	e.gcp = fakes.NewGCP()
	e.gcp.Token = adminGCPToken
	gcpSrv := httptest.NewServer(e.gcp)
	t.Cleanup(gcpSrv.Close)
	t.Setenv("AGENTCTL_FAKE_GCP_TOKEN", adminGCPToken)

	kube := fakes.NewKube(adminKubeToken)
	kubeSrv := httptest.NewServer(kube)
	t.Cleanup(kubeSrv.Close)
	kc := filepath.Join(t.TempDir(), "kubeconfig")
	if err := kube.WriteKubeconfig(kc, kubeSrv.URL); err != nil {
		t.Fatal(err)
	}

	var err error
	e.gh, err = fakes.NewGitHub()
	if err != nil {
		t.Fatal(err)
	}
	ghSrv := httptest.NewServer(e.gh)
	t.Cleanup(ghSrv.Close)

	if err := a.WS.UpdateConfigState(func(c *workspace.Config, st *model.State) error {
		c.Modules["aws"] = map[string]any{"endpoint": stsSrv.URL, "region": "us-east-1"}
		c.Modules["gcp"] = map[string]any{"project": "proj-1", "access_token_env": "AGENTCTL_FAKE_GCP_TOKEN",
			"iam_endpoint": gcpSrv.URL, "crm_endpoint": gcpSrv.URL, "iamcredentials_endpoint": gcpSrv.URL}
		c.Modules["kubernetes"] = map[string]any{"kubeconfig": kc}
		c.Modules["github"] = map[string]any{"api_url": ghSrv.URL, "app_id": e.gh.AppID, "app_key_secret": "gh-app"}
		st.Secrets["gh-app"] = string(e.gh.KeyPEM())
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "other", Runtime: model.Runtime{Type: "remote"}}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		name, mod string
		spec      map[string]any
	}{
		{"gcp-r", "gcp", map[string]any{"roles": []any{"roles/storage.objectViewer"}}},
		{"gcp-o", "gcp", map[string]any{"roles": []any{"roles/bigquery.dataViewer"}}},
		{"kube-r", "kubernetes", map[string]any{"namespace": "default", "cluster_role": "view"}},
		{"gh-r", "github", map[string]any{"owner": "acme", "repositories": []any{"api"}, "permissions": map[string]any{"contents": "read"}}},
	} {
		if _, err := a.CreateRole(r.name, r.mod, "", r.spec); err != nil {
			t.Fatalf("role %s: %v", r.name, err)
		}
	}
	for _, b := range [][2]string{{"rem", "gcp-r"}, {"rem", "kube-r"}, {"rem", "gh-r"}, {"other", "gcp-o"}} {
		if _, err := a.Bind(b[0], b[1], ""); err != nil {
			t.Fatalf("bind %v: %v", b, err)
		}
	}
	e.bindAWS(t, "rem", "aws-r")
	e.bindAWS(t, "other", "aws-o")

	e.sock = a.ControlSocket()
	srv := control.NewServer(e.sock, a.ControlTokens(), a.HeartbeatStore(), nil)
	a.RegisterCreds(srv)
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = srv.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	for _, n := range []string{"rem", "other"} {
		tok, err := control.NewToken()
		if err != nil {
			t.Fatal(err)
		}
		st, _ := a.Load()
		ag, _ := st.Agent(n)
		if err := a.ControlTokens().Set(ag.ID, tok); err != nil {
			t.Fatal(err)
		}
		e.tokens[n] = tok
	}
	t.Setenv(control.TokenFileEnv, "")
	return e
}

// bindAWS adds an AWS role and binding straight to the state: the IAM side
// (creating the role) is the aws module's own, tested elsewhere; here only
// issuing matters, so the fake STS is told the role exists.
func (e *credsEnv) bindAWS(t *testing.T, agent, role string) {
	t.Helper()
	arn := "arn:aws:iam::123456789012:role/agentctl-" + agent + "--" + role
	e.sts.AddRole(arn)
	if _, err := e.a.CreateRole(role, "aws", "", map[string]any{"actions": []any{"s3:GetObject"}, "resources": []any{"arn:aws:s3:::b/*"}}); err != nil {
		t.Fatalf("aws role: %v", err)
	}
	if err := e.a.WS.Update(func(st *model.State) error {
		ag, _ := st.Agent(agent)
		r, _ := st.Role(role)
		st.Bindings = append(st.Bindings, &model.Binding{ID: model.NewID("bd"), AgentID: ag.ID, RoleID: r.ID, State: map[string]string{"role_arn": arn}, CreatedAt: e.now, CreatedBy: "test"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func (e *credsEnv) ask(token, module string) (control.Response, error) {
	return control.Do(context.Background(), control.URL(e.sock), control.Request{Type: "creds", Token: token, Module: module}, 30*time.Second)
}

func (e *credsEnv) audit(t *testing.T, action string) []model.AuditEntry {
	t.Helper()
	st, err := e.a.Load()
	if err != nil {
		t.Fatal(err)
	}
	var out []model.AuditEntry
	for _, en := range st.Audit {
		if en.Action == action {
			out = append(out, en)
		}
	}
	return out
}

func roleNames(c *control.Creds) string {
	var n []string
	for _, r := range c.Roles {
		n = append(n, r.Module+"/"+r.Role)
	}
	return strings.Join(n, ",")
}

func TestCredsOnlyTheAgentsOwnRoles(t *testing.T) {
	e := newCredsEnv(t)
	resp, err := e.ask(e.tokens["rem"], "")
	if err != nil {
		t.Fatal(err)
	}
	c := resp.Creds
	if got := roleNames(c); got != "aws/aws-r,github/gh-r,gcp/gcp-r,kubernetes/kube-r" && len(c.Roles) != 4 {
		t.Fatalf("roles = %s", got)
	}
	for _, want := range []string{"aws/aws-r", "gcp/gcp-r", "github/gh-r", "kubernetes/kube-r"} {
		if !strings.Contains(roleNames(c), want) {
			t.Fatalf("missing %s in %s", want, roleNames(c))
		}
	}
	for _, f := range []string{"aws-credentials", "gcp-access-token", "kubeconfig", "github-token"} {
		if c.Files[f] == "" {
			t.Errorf("file %s missing (have %v)", f, mapKeys(c.Files))
		}
	}
	if c.Env["AWS_SHARED_CREDENTIALS_FILE"] != "${AGENTCTL_CREDENTIALS_DIR}/aws-credentials" || c.Env["AWS_PROFILE"] != "aws-r" {
		t.Fatalf("env = %v", c.Env)
	}
	if c.Expires == nil || !c.Expires.After(e.now) {
		t.Fatalf("expires = %v", c.Expires)
	}
	// Only this agent's role was assumed; the other agent's never was.
	if e.sts.Calls["arn:aws:iam::123456789012:role/agentctl-rem--aws-r"] != 1 || e.sts.Calls["arn:aws:iam::123456789012:role/agentctl-other--aws-o"] != 0 {
		t.Fatalf("sts calls = %v", e.sts.Calls)
	}
	// Nothing of the operator's, and nothing of the other agent's, in the answer or the audit.
	raw, _ := json.Marshal(resp)
	st, _ := e.a.Load()
	for _, secret := range []string{adminAWSKey, adminAWSSecret, adminGCPToken, adminKubeToken, "BEGIN RSA PRIVATE KEY", "agentctl-other", "other"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("answer contains %q", secret)
		}
	}
	for _, en := range st.Audit {
		line := en.Actor + en.Action + en.Target + en.Detail
		for _, secret := range []string{adminAWSSecret, adminGCPToken, adminKubeToken, "ghs_", "fakesecret", "FakeSessionToken", e.tokens["rem"], c.Files["gcp-access-token"]} {
			if strings.TrimSpace(secret) != "" && strings.Contains(line, strings.TrimSpace(secret)) {
				t.Errorf("audit entry %s/%s contains a secret value %q", en.Action, en.Target, secret)
			}
		}
	}
	// The other agent gets its own, and only its own.
	o, err := e.ask(e.tokens["other"], "")
	if err != nil {
		t.Fatal(err)
	}
	if got := roleNames(o.Creds); !strings.Contains(got, "aws/aws-o") || strings.Contains(got, "aws-r") || strings.Contains(got, "gcp-r") {
		t.Fatalf("other roles = %s", got)
	}
	// the module filter
	g, err := e.ask(e.tokens["rem"], "gcp")
	if err != nil || roleNames(g.Creds) != "gcp/gcp-r" || g.Creds.Files["aws-credentials"] != "" {
		t.Fatalf("gcp only: %v %v", err, g.Creds)
	}
	// every issuance is audited with agent, roles and expiry
	au := e.audit(t, "creds.issue")
	if len(au) != 3 || au[0].Actor != "agent:rem" || au[0].Target != "rem" || !strings.Contains(au[0].Detail, "aws/aws-r until 2026-12-15T11:00:00Z") || !strings.Contains(au[0].Detail, "from ") {
		t.Fatalf("audit = %+v", au)
	}
}

func mapKeys(m map[string]string) []string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	return k
}

func TestCredsRevokedAgentGetsNothing(t *testing.T) {
	e := newCredsEnv(t)
	if _, err := e.ask(e.tokens["rem"], ""); err != nil {
		t.Fatal(err)
	}
	calls := len(e.sts.Durations)
	if err := e.a.RevokeAgent("rem"); err != nil {
		t.Fatal(err)
	}
	resp, err := e.ask(e.tokens["rem"], "")
	if !errors.Is(err, control.ErrUnauthorized) || resp.Creds != nil {
		t.Fatalf("after revoke: %v %+v", err, resp)
	}
	if len(e.sts.Durations) != calls {
		t.Fatal("a revoked agent caused a mint")
	}
	if _, err := e.ask(e.tokens["other"], ""); err != nil {
		t.Fatalf("revoking rem hurt other: %v", err)
	}
}

func TestCredsUnbindAndExpiryStopIssuance(t *testing.T) {
	e := newCredsEnv(t)
	if err := e.a.Unbind("rem", "gcp-r", ModeKeep); err != nil {
		t.Fatalf("unbind: %v", err)
	}
	resp, err := e.ask(e.tokens["rem"], "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(roleNames(resp.Creds), "gcp") || resp.Creds.Files["gcp-access-token"] != "" {
		t.Fatalf("unbound role still issued: %s", roleNames(resp.Creds))
	}
	// an expired binding is skipped
	if err := e.a.WS.Update(func(st *model.State) error {
		past := e.now.Add(-time.Minute)
		ag, _ := st.Agent("rem")
		for i := range st.Bindings {
			if st.Bindings[i].AgentID == ag.ID && st.RoleByID(st.Bindings[i].RoleID).Module == "kubernetes" {
				st.Bindings[i].ExpiresAt = &past
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.now = e.now.Add(15 * time.Minute) // past the rate-limit slot, not needed but harmless
	resp, err = e.ask(e.tokens["rem"], "")
	if err != nil || strings.Contains(roleNames(resp.Creds), "kubernetes") {
		t.Fatalf("expired binding issued: %v %s", err, roleNames(resp.Creds))
	}
}

func TestCredsOnlyForRemoteAgents(t *testing.T) {
	e := newCredsEnv(t)
	loc, err := e.a.CreateAgent(CreateAgentOpts{Name: "loc", Kind: "custom", Runtime: model.Runtime{Type: "none"}})
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := control.NewToken()
	if err := e.a.ControlTokens().Set(loc.ID, tok); err != nil {
		t.Fatal(err)
	}
	resp, err := e.ask(tok, "")
	if err == nil || resp.Creds != nil || !strings.Contains(err.Error(), "only for remote agents") {
		t.Fatalf("non-remote agent: %v %+v", err, resp)
	}
}

func TestCredsPartialFailureLeaksNoCause(t *testing.T) {
	e := newCredsEnv(t)
	e.sts.RemoveRole("arn:aws:iam::123456789012:role/agentctl-rem--aws-r")
	resp, err := e.ask(e.tokens["rem"], "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(resp.Creds.Failed, ",") != "aws/aws-r" || strings.Contains(roleNames(resp.Creds), "aws") {
		t.Fatalf("failed=%v roles=%s", resp.Creds.Failed, roleNames(resp.Creds))
	}
	raw, _ := json.Marshal(resp)
	if strings.Contains(string(raw), "arn:aws") || strings.Contains(string(raw), "AccessDenied") {
		t.Fatalf("cause text reached the agent: %s", raw)
	}
	if au := e.audit(t, "creds.issue"); len(au) != 1 || !strings.Contains(au[0].Detail, "failed:") || !strings.Contains(au[0].Detail, "aws-r") {
		t.Fatalf("audit has no failure: %+v", au)
	}
}

func TestCredsRateLimitAndAuditCap(t *testing.T) {
	e := newCredsEnv(t)
	for i := 0; i < CredsLimit; i++ {
		if _, err := e.ask(e.tokens["rem"], "gcp"); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	mints := len(e.sts.Durations)
	for i := 0; i < 5; i++ {
		_, err := e.ask(e.tokens["rem"], "")
		if err == nil || !strings.Contains(err.Error(), "rate limited: retry in ") || !errors.Is(err, control.ErrRejected) {
			t.Fatalf("over the limit: %v", err)
		}
	}
	if len(e.sts.Durations) != mints {
		t.Fatal("a refused request still minted credentials")
	}
	if n := len(e.audit(t, "creds.limited")); n != 1 {
		t.Fatalf("%d creds.limited entries for 5 refusals, want 1", n)
	}
	if n := len(e.audit(t, "creds.issue")); n != CredsLimit {
		t.Fatalf("%d creds.issue entries, want %d", n, CredsLimit)
	}
	// another agent has its own allowance
	if _, err := e.ask(e.tokens["other"], "gcp"); err != nil {
		t.Fatalf("other agent limited by rem: %v", err)
	}
	e.now = e.now.Add(CredsWindow + time.Second)
	if _, err := e.ask(e.tokens["rem"], "gcp"); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}

func TestCredsFailClosedWhenAuditFails(t *testing.T) {
	e := newCredsEnv(t)
	e.a.credsAudit = func(string, string, string) error { return errors.New("disk full") }
	resp, err := e.ask(e.tokens["rem"], "gcp")
	if err == nil || resp.Creds != nil || strings.Contains(err.Error(), "disk full") {
		t.Fatalf("audit failure: %v %+v", err, resp)
	}
}

func TestCredsRefusedDuringRotation(t *testing.T) {
	e := newCredsEnv(t)
	st, _ := e.a.Load()
	ag, _ := st.Agent("rem")
	t1 := e.tokens["rem"]
	if err := e.a.ControlTokens().Do(func(x *control.Tx) error { return x.MarkRotate(ag.ID, 10*time.Minute) }); err != nil {
		t.Fatal(err)
	}
	mints := len(e.sts.Durations)
	for i := 0; i < CredsLimit+2; i++ { // refusals give their slot back
		_, err := e.ask(t1, "")
		if err == nil || !strings.Contains(err.Error(), "token rotated, use the new token") || errors.Is(err, control.ErrUnauthorized) {
			t.Fatalf("old token during a rotation: %v", err)
		}
	}
	if len(e.sts.Durations) != mints {
		t.Fatal("a superseded token caused a mint")
	}
	// the agent picks up the new token the usual way (a request that can store it) and then issues
	t2 := e.a.ControlTokens().PendingFor(ag.ID, t1)
	if t2 == "" {
		t.Fatal("no pending token")
	}
	if _, err := e.ask(t2, "gcp"); err != nil {
		t.Fatalf("new token: %v", err)
	}
	if _, err := e.ask(t1, "gcp"); err == nil {
		t.Fatal("the old token still works after the new one was used")
	}
	// a token inside its grace window (rotated out) is refused as well
	t3, _ := control.NewToken()
	if err := e.a.ControlTokens().Do(func(x *control.Tx) error { return x.Rotate(ag.ID, t3, 10*time.Minute) }); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ask(t2, "gcp"); err == nil || !strings.Contains(err.Error(), "token rotated") {
		t.Fatalf("token in its grace window: %v", err)
	}
	if _, err := e.ask(t3, "gcp"); err != nil {
		t.Fatalf("token after rotation: %v", err)
	}
}

func TestCredsAuditFailureGivesTheSlotBack(t *testing.T) {
	e := newCredsEnv(t)
	fail := true
	e.a.credsAudit = func(agentID, action, detail string) error {
		if fail {
			return errors.New("busy")
		}
		return nil
	}
	for i := 0; i < CredsLimit+3; i++ {
		if _, err := e.ask(e.tokens["rem"], "gcp"); err == nil || !strings.Contains(err.Error(), "try again shortly") || strings.Contains(err.Error(), "rate limited") {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	fail = false
	if _, err := e.ask(e.tokens["rem"], "gcp"); err != nil {
		t.Fatalf("after the audit recovered: %v", err)
	}
}

func TestCredsAuditLockBusyFailsFast(t *testing.T) {
	e := newCredsEnv(t)
	old := credsAuditWait
	credsAuditWait = 100 * time.Millisecond
	defer func() { credsAuditWait = old }()
	release, held := make(chan struct{}), make(chan struct{})
	go func() {
		_ = e.a.WS.Update(func(*model.State) error { close(held); <-release; return errors.New("no change") })
	}()
	<-held
	start := time.Now()
	resp, err := e.ask(e.tokens["rem"], "gcp")
	if err == nil || resp.Creds != nil || !strings.Contains(err.Error(), "try again shortly") || time.Since(start) > 5*time.Second {
		t.Fatalf("lock busy: %v after %v", err, time.Since(start))
	}
	close(release)
	time.Sleep(100 * time.Millisecond)
	if _, err := e.ask(e.tokens["rem"], "gcp"); err != nil {
		t.Fatalf("after the lock was freed: %v", err)
	}
	if n := len(e.audit(t, "creds.issue")); n != 1 {
		t.Fatalf("%d issue entries, want 1 (the busy request issued nothing)", n)
	}
}

func TestCredsRefusalForNonRemoteKeepsTheAllowance(t *testing.T) {
	e := newCredsEnv(t)
	loc, _ := e.a.CreateAgent(CreateAgentOpts{Name: "loc", Kind: "custom", Runtime: model.Runtime{Type: "none"}})
	tok, _ := control.NewToken()
	_ = e.a.ControlTokens().Set(loc.ID, tok)
	for i := 0; i < CredsLimit+3; i++ {
		if _, err := e.ask(tok, ""); err == nil || !strings.Contains(err.Error(), "only for remote agents") {
			t.Fatalf("request %d: %v", i, err)
		}
	}
}

func TestCredsAnswerCarriesServerTTL(t *testing.T) {
	e := newCredsEnv(t)
	resp, err := e.ask(e.tokens["rem"], "aws")
	if err != nil {
		t.Fatal(err)
	}
	if resp.Creds.TTLSeconds != 3600 {
		t.Fatalf("ttl = %d, want 3600 (server clock)", resp.Creds.TTLSeconds)
	}
}
