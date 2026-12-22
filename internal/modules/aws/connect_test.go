package aws

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aws/smithy-go"

	"github.com/Enforc3rr/agentctl/internal/fakes"
	"github.com/Enforc3rr/agentctl/internal/module"
)

func TestConnectionsFromAccountsAndLegacy(t *testing.T) {
	m := &Module{}
	conns, err := m.Connections(&module.Env{Config: map[string]any{"accounts": []any{
		map[string]any{"name": "prod", "id": "111111111111", "profile": "prod-admin"},
		map[string]any{"name": "sandbox", "id": "444444444444", "admin_role_arn": "arn:aws:iam::444444444444:role/OrganizationAccountAccessRole"},
	}}})
	if err != nil || len(conns) != 2 || conns[0].Name != "prod" || conns[0].Label != "prod  111111111111" ||
		conns[0].Detail != "profile prod-admin"+module.NotConnectedHere || !strings.Contains(conns[1].Detail, "admin role arn:aws:iam::444444444444") {
		t.Fatalf("%+v %v", conns, err)
	}
	conns, _ = m.Connections(&module.Env{Config: map[string]any{"profile": "work"}})
	if len(conns) != 1 || conns[0].Name != "default" || !strings.Contains(conns[0].Label, "profile work") {
		t.Fatalf("legacy profile: %+v", conns)
	}
	conns, _ = m.Connections(&module.Env{Config: map[string]any{}})
	if len(conns) != 1 || conns[0].Name != "default" || !strings.Contains(conns[0].Label, "default credential chain") {
		t.Fatalf("legacy chain: %+v", conns)
	}
	if m.ConnectionField() != "account" {
		t.Fatal("field")
	}
	var _ module.Connector = m
}

func TestDiscoverReadsFilesAndRunsNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script credential_process")
	}
	marker := filepath.Join(t.TempDir(), "ran")
	cfg := optConfig + "\n[profile proc]\ncredential_process = sh -c 'touch " + marker + "'\n\n[profile chained]\nrole_arn = arn:aws:iam::777777777777:role/X\nsource_profile = proc\n"
	env := profileEnv(t, fakes.NewSTS(optKey), cfg, optCreds, []any{map[string]any{"name": "w", "id": "123456789012", "profile": "work"}})
	st, err := (&Module{}).Discover(env)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]module.ConnectCandidate{}
	for _, c := range st.Candidates {
		by[c.ID] = c
	}
	if c := by["sso"]; c.Columns[1] != "555555555555" || c.Columns[2] != "SSO" || c.Consent {
		t.Fatalf("sso %+v", c)
	}
	if c := by["proc"]; !c.Consent || c.Columns[2] != "credential_process" || c.Warning == "" {
		t.Fatalf("proc %+v", c)
	}
	if c := by["chained"]; !c.Consent || c.Columns[1] != "777777777777" {
		t.Fatalf("a profile that chains to a program must ask too: %+v", c)
	}
	if c := by["work"]; !c.Connected || c.Consent || c.Columns[2] != "access keys" {
		t.Fatalf("work %+v", c)
	}
	if c := by["viarole"]; c.Columns[1] != "666666666666" || !strings.HasPrefix(c.Columns[2], "role via work") {
		t.Fatalf("viarole %+v", c)
	}
	if len(st.Headers) != 3 || len(st.Manual) != 3 || st.ManualLabel == "" {
		t.Fatalf("step %+v", st)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("Discover ran a credential_process")
	}
	if b, _ := os.ReadFile(marker); len(b) > 0 {
		t.Fatal("ran")
	}
}

func TestConnectChecksWithSTSAndReturnsEntries(t *testing.T) {
	env := profileEnv(t, fakes.NewSTS(optKey), optConfig, optCreds, nil)
	patch, err := (&Module{}).Connect(env, map[string]string{"work": "ops"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if patch.Key != "accounts" || len(patch.Add) != 1 || module.Str(patch.Add[0], "name") != "ops" ||
		module.Str(patch.Add[0], "id") != "123456789012" || module.Str(patch.Add[0], "profile") != "work" {
		t.Fatalf("patch %+v", patch)
	}
	if len(patch.Checked) != 1 || patch.Checked[0] != "ops: STS says account 123456789012" {
		t.Fatalf("checked %v", patch.Checked)
	}
	if _, err := (&Module{}).Connect(env, map[string]string{"ghost": "x"}, nil, nil); err == nil {
		t.Fatal("unknown profile accepted")
	}
	if _, err := (&Module{}).Connect(env, map[string]string{"broken": "b"}, nil, nil); err == nil {
		t.Fatal("a profile STS rejects was accepted")
	}
}

func TestConnectRefusesAProfileThatRunsAProgramWithoutConsent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script credential_process")
	}
	marker := filepath.Join(t.TempDir(), "ran")
	cfg := "[profile proc]\ncredential_process = sh -c 'touch " + marker + "; exit 1'\n"
	env := profileEnv(t, fakes.NewSTS(optKey), cfg, optCreds, nil)
	_, err := (&Module{}).Connect(env, map[string]string{"proc": "p"}, nil, nil)
	var ce *module.ConsentError
	if !errors.As(err, &ce) || ce.ID != "proc" {
		t.Fatalf("want a consent error, got %v", err)
	}
	if _, serr := os.Stat(marker); serr == nil {
		t.Fatal("the program ran without consent")
	}
	// another candidate's consent does not cover it
	if _, err := (&Module{}).Connect(env, map[string]string{"proc": "p"}, nil, []string{"other"}); !errors.As(err, &ce) {
		t.Fatalf("consent for another id accepted: %v", err)
	}
	// with consent it runs (and fails to sign in here: the point is it was allowed)
	if _, err := (&Module{}).Connect(env, map[string]string{"proc": "p"}, nil, []string{"proc"}); err == nil || errors.As(err, &ce) {
		t.Fatalf("with consent: %v", err)
	}
	if _, serr := os.Stat(marker); serr != nil {
		t.Fatal("the program did not run after consent")
	}
}

func TestConnectRefusesSTSAccountMismatch(t *testing.T) {
	env := profileEnv(t, fakes.NewSTS(optKey), "", optCreds, nil)
	_, err := (&Module{}).Connect(env, nil, map[string]any{"name": "sandbox", "id": "444444444444", "profile": "work"}, nil)
	if err == nil || !strings.Contains(err.Error(), "STS reports account 123456789012, not 444444444444") {
		t.Fatalf("err %v", err)
	}
	if _, err := (&Module{}).Connect(env, nil, map[string]any{"name": "x", "id": "123456789012", "profile": "work"}, nil); err != nil {
		t.Fatalf("matching id refused: %v", err)
	}
}

func TestConnectAdminRoleManual(t *testing.T) {
	st := fakes.NewSTS(optKey)
	arn := "arn:aws:iam::123456789012:role/OrganizationAccountAccessRole"
	st.AddRole(arn)
	env := profileEnv(t, st, "", "", nil)
	t.Setenv("AWS_ACCESS_KEY_ID", optKey)
	t.Setenv("AWS_SECRET_ACCESS_KEY", "s")
	p, err := (&Module{}).Connect(env, nil, map[string]any{"name": "sandbox", "id": "123456789012", "admin_role_arn": arn}, nil)
	if err != nil || module.Str(p.Add[0], "admin_role_arn") != arn || module.Str(p.Add[0], "profile") != "" {
		t.Fatalf("patch %+v %v", p, err)
	}
	if _, err := (&Module{}).Connect(env, nil, map[string]any{"name": "sandbox", "id": "111111111111", "admin_role_arn": arn}, nil); err == nil || !strings.Contains(err.Error(), "not 111111111111") {
		t.Fatalf("role of another account accepted: %v", err)
	}
	if _, err := (&Module{}).Connect(env, nil, map[string]any{"name": "x", "id": "123456789012"}, nil); err == nil {
		t.Fatal("a manual entry without a role accepted")
	}
	if _, err := (&Module{}).Connect(env, nil, map[string]any{"name": "x", "id": "12", "admin_role_arn": arn}, nil); err == nil {
		t.Fatal("bad id accepted")
	}
}

func TestDisconnect(t *testing.T) {
	m := &Module{}
	env := &module.Env{Config: map[string]any{"accounts": []any{map[string]any{"name": "prod", "id": "111111111111", "profile": "p"}}}}
	p, err := m.Disconnect(env, "prod")
	if err != nil || p.Key != "accounts" || len(p.Remove) != 1 || p.Remove[0] != "prod" {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := m.Disconnect(env, "ghost"); err == nil {
		t.Fatal("missing account")
	}
	if _, err := m.Disconnect(&module.Env{Config: map[string]any{}}, "default"); err == nil || !strings.Contains(err.Error(), "config unset") {
		t.Fatalf("legacy: %v", err)
	}
}

func TestEnvConnectionFillsAnEmptyAccount(t *testing.T) {
	m := &Module{}
	env := &module.Env{Config: map[string]any{"accounts": []any{
		map[string]any{"name": "prod", "id": "111111111111", "profile": "a"},
		map[string]any{"name": "dev", "id": "222222222222", "profile": "b"},
	}}}
	spec := map[string]any{"actions": []any{"s3:GetObject"}}
	if err := m.ValidateRole(env, spec); err == nil || !strings.Contains(err.Error(), "several accounts") {
		t.Fatalf("without a connection: %v", err)
	}
	env.Connection = "dev"
	if err := m.ValidateRole(env, spec); err != nil {
		t.Fatalf("with Env.Connection: %v", err)
	}
	env.Connection = "ghost"
	if err := m.ValidateRole(env, spec); err == nil {
		t.Fatal("unknown connection accepted")
	}
	// the spec's own account wins
	env.Connection = "ghost"
	if err := m.ValidateRole(env, map[string]any{"account": "prod", "actions": []any{"s3:GetObject"}}); err != nil {
		t.Fatalf("explicit account: %v", err)
	}
	// the legacy implicit connection
	legacy := &module.Env{Config: map[string]any{}, Connection: "default"}
	if err := m.ValidateRole(legacy, spec); err != nil {
		t.Fatalf("legacy default: %v", err)
	}
}

// Connect pins the connection on this machine; every use compares it.
func TestFingerprintRecordedAtConnectAndCheckedOnUse(t *testing.T) {
	env := profileEnv(t, fakes.NewSTS(optKey), optConfig, optCreds, nil)
	m := &Module{}
	patch, err := m.Connect(env, map[string]string{"work": "ops"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !module.HasFingerprint(env.CacheDir, "ops") {
		t.Fatal("Connect recorded nothing")
	}
	entry := patch.Add[0]
	env.Config["accounts"] = []any{entry}
	s := parseSettings(env.Config)
	acct := &account{Name: "ops", ID: "123456789012", Profile: "work"}
	if _, err := connect(env, s, acct); err != nil {
		t.Fatalf("connected entry refused: %v", err)
	}
	if conns, _ := m.Connections(env); strings.Contains(conns[0].Detail, "not connected") {
		t.Fatalf("detail still says not connected: %q", conns[0].Detail)
	}
	// a committed change points the name at another profile
	_, err = connect(env, s, &account{Name: "ops", ID: "123456789012", Profile: "viarole"})
	if err == nil || !strings.Contains(err.Error(), "changed since you connected it on this machine") || !strings.Contains(err.Error(), "profile") {
		t.Fatalf("re-pointed profile: %v", err)
	}
	// the sign-in of the same profile changed (it now signs in with a program)
	if err := os.WriteFile(os.Getenv("AWS_CONFIG_FILE"), []byte(optConfig+"\n[profile work]\ncredential_process = /bin/true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := connect(env, s, acct); err == nil || !strings.Contains(err.Error(), "sign_in") {
		t.Fatalf("sign-in change: %v", err)
	}
	// a name never connected here
	if _, err := connect(env, s, &account{Name: "other", ID: "123456789012", Profile: "work"}); err == nil || !strings.Contains(err.Error(), "was not connected on this machine") {
		t.Fatalf("never connected: %v", err)
	}
	// an entry NAMED default is refused, not exempted
	if err := checkConnectionFingerprint(env, s, &account{Name: "default", ID: "123456789012", Profile: "work"}); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("default entry: %v", err)
	}
	if _, err := connect(env, s, &account{Name: "Default", ID: "123456789012", Profile: "work"}); err == nil {
		t.Fatal("connect accepted an entry named Default")
	}
}

func TestFingerprintCoversAdminRoleAndDisconnectForgets(t *testing.T) {
	st := fakes.NewSTS(optKey)
	arn := "arn:aws:iam::123456789012:role/OrganizationAccountAccessRole"
	st.AddRole(arn)
	env := profileEnv(t, st, "", "", nil)
	t.Setenv("AWS_ACCESS_KEY_ID", optKey)
	t.Setenv("AWS_SECRET_ACCESS_KEY", "s")
	m := &Module{}
	p, err := m.Connect(env, nil, map[string]any{"name": "sandbox", "id": "123456789012", "admin_role_arn": arn}, nil)
	if err != nil {
		t.Fatal(err)
	}
	env.Config["accounts"] = []any{p.Add[0]}
	s := parseSettings(env.Config)
	if err := checkConnectionFingerprint(env, s, &s.Accounts[0]); err != nil {
		t.Fatal(err)
	}
	other := s.Accounts[0]
	other.AdminRoleARN = "arn:aws:iam::123456789012:role/Other"
	if err := checkConnectionFingerprint(env, s, &other); err == nil || !strings.Contains(err.Error(), "admin_role_arn") {
		t.Fatalf("admin role change: %v", err)
	}
	if _, err := m.Disconnect(env, "sandbox"); err != nil {
		t.Fatal(err)
	}
	if module.HasFingerprint(env.CacheDir, "sandbox") {
		t.Fatal("disconnect kept the fingerprint")
	}
}

func TestFriendlyMapsCommonFailures(t *testing.T) {
	cases := []struct{ in, want string }{
		{"failed to refresh cached credentials, the SSO session has expired or is invalid: open /h/.aws/sso/cache/abc.json", "SSO session expired or never started: run aws sso login --profile prod"},
		{"operation error STS: GetCallerIdentity, get identity: failed to retrieve credentials: NoCredentialProviders", "no credentials for profile prod"},
		{"Get \"https://sts.amazonaws.com\": dial tcp: lookup sts.amazonaws.com: no such host", "cannot reach AWS STS"},
		{"failed to get shared config profile, prod", "no such profile prod"},
	}
	for _, c := range cases {
		err := friendly(errors.New(c.in), "prod")
		var fe *module.FriendlyError
		if !errors.As(err, &fe) || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%q -> %v", c.in, err)
		}
		if strings.Contains(err.Error(), "/h/.aws") || fe.Detail() != c.in {
			t.Errorf("short line leaks or detail lost: %q / %q", err, fe.Detail())
		}
	}
	err := friendly(&smithy.GenericAPIError{Code: "AccessDenied", Message: "nope"}, "prod")
	if !strings.HasPrefix(err.Error(), "access denied for profile prod") {
		t.Errorf("access denied: %v", err)
	}
}

func TestMismatchIsOneShortLine(t *testing.T) {
	env := profileEnv(t, fakes.NewSTS(optKey), "", optCreds, nil)
	_, err := (&Module{}).Connect(env, nil, map[string]any{"name": "s", "id": "444444444444", "profile": "work"}, nil)
	if err == nil || !strings.Contains(err.Error(), "STS reports account 123456789012, not 444444444444, for profile work") {
		t.Fatalf("err %v", err)
	}
}

func TestStaticKeysInConfigShowAccessKeys(t *testing.T) {
	cfg := "[profile inconf]\naws_access_key_id = AKIAXXXX\naws_secret_access_key = s\n\n[profile plain]\nregion = us-east-1\n"
	env := profileEnv(t, fakes.NewSTS(optKey), cfg, optCreds, nil)
	st, err := (&Module{}).Discover(env)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range st.Candidates {
		switch c.ID {
		case "inconf":
			if c.Columns[2] != "access keys" {
				t.Errorf("inconf: %v", c.Columns)
			}
		case "plain":
			if c.Columns[2] != "default chain" {
				t.Errorf("plain: %v", c.Columns)
			}
		}
	}
}

func TestConsentHintCarriesTheCleanedCommand(t *testing.T) {
	long := strings.Repeat("a", 80)
	cfg := "[profile p1]\ncredential_process = /usr/bin/false\n\n[profile p2]\ncredential_process = /bin/x \x1b[31m" + long + "\n\n[profile p3]\nrole_arn = arn:aws:iam::777777777777:role/X\nsource_profile = p1\n"
	env := profileEnv(t, fakes.NewSTS(optKey), cfg, optCreds, nil)
	st, _ := (&Module{}).Discover(env)
	by := map[string]module.ConnectCandidate{}
	for _, c := range st.Candidates {
		by[c.ID] = c
	}
	if by["p1"].Hint != "/usr/bin/false" || by["p3"].Hint != "/usr/bin/false" {
		t.Errorf("hints %q %q", by["p1"].Hint, by["p3"].Hint)
	}
	h := by["p2"].Hint
	if strings.ContainsRune(h, 0x1b) || !strings.HasSuffix(h, "…") || len([]rune(h)) != 61 {
		t.Errorf("p2 hint %q", h)
	}
}

func TestDefaultChainIsOnlyAnAccountWhenCredentialsAreInSight(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "none-config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "none-creds"))
	for _, k := range []string{"AWS_ACCESS_KEY_ID", "AWS_PROFILE", "AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_CONTAINER_CREDENTIALS_FULL_URI"} {
		t.Setenv(k, "")
	}
	m := &Module{}
	conns, _ := m.Connections(&module.Env{Config: map[string]any{}})
	if len(conns) != 1 || !conns[0].Unconfirmed {
		t.Fatalf("nothing on this machine shows credentials: %+v", conns)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAFAKE")
	conns, _ = m.Connections(&module.Env{Config: map[string]any{}})
	if len(conns) != 1 || conns[0].Unconfirmed {
		t.Fatalf("keys in the environment: %+v", conns)
	}
	step, _ := m.Discover(&module.Env{Config: map[string]any{}})
	if !strings.Contains(step.Empty, "aws configure sso") {
		t.Fatalf("empty text %q", step.Empty)
	}
}
