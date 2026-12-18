package aws

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/fakes"
	"github.com/Enforc3rr/agentctl/internal/module"
)

const optKey = "AKIAOPERATORFAKE"

// profileEnv points the SDK at temp shared files with the given contents and
// at a fake STS. The environment holds a key the fake does not know, so a
// profile only works if its own credentials are used.
func profileEnv(t *testing.T, st *fakes.STS, config, creds string, accounts []any) *module.Env {
	t.Helper()
	srv := httptest.NewServer(st)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	cf, kf := filepath.Join(dir, "config"), filepath.Join(dir, "credentials")
	if err := os.WriteFile(cf, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kf, []byte(creds), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_CONFIG_FILE", cf)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", kf)
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAUNKNOWNTOFAKE")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "envsecret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_PROFILE", "")
	cfg := map[string]any{"endpoint": srv.URL, "region": "us-east-1"}
	if accounts != nil {
		cfg["accounts"] = accounts
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return &module.Env{Ctx: ctx, Config: cfg, CacheDir: t.TempDir()}
}

// connectedHere records the fingerprint Connect would have, so connect() trusts the entry.
func connectedHere(t *testing.T, env *module.Env, a *account) {
	t.Helper()
	if err := module.RecordFingerprint(env.CacheDir, a.connName(), connectionFingerprint(parseSettings(env.Config), a)); err != nil {
		t.Fatal(err)
	}
}

func byValue(opts []module.FieldOption) map[string]module.FieldOption {
	m := map[string]module.FieldOption{}
	for _, o := range opts {
		m[o.Value] = o
	}
	return m
}

const optConfig = `[default]
region = us-east-1

[profile sso]
sso_account_id = 555555555555
sso_start_url = https://example.invalid/start

[profile viarole]
role_arn = arn:aws:iam::666666666666:role/Admin
source_profile = work

[profile work]
aws_access_key_id = AKIAOPERATORFAKE
aws_secret_access_key = SECRETVALUEMUSTNEVERSHOW

[sso-session ignored]
sso_region = us-east-1
`

const optCreds = `[work]
aws_access_key_id = AKIAOPERATORFAKE
aws_secret_access_key = SECRETVALUEMUSTNEVERSHOW

[broken]
aws_access_key_id = AKIABROKENNOTKNOWN
aws_secret_access_key = SECRETVALUEMUSTNEVERSHOW2
`

func TestFieldOptionsProfilesAndConfigured(t *testing.T) {
	st := fakes.NewSTS(optKey) // account 123456789012
	env := profileEnv(t, st, optConfig, optCreds, []any{
		map[string]any{"name": "prod", "id": "123456789012", "admin_role_arn": "arn:aws:iam::123456789012:role/x"},
		map[string]any{"name": "dev", "id": "222222222222", "profile": "sso"},
	})
	opts, err := (&Module{}).FieldOptions(env, "account")
	if err != nil {
		t.Fatal(err)
	}
	if opts[0].Value != "prod" || opts[1].Value != "dev" {
		t.Fatalf("configured accounts must come first: %+v", opts)
	}
	v := byValue(opts)
	// work resolves through STS to the same account as prod: no extra row, hint says so
	if _, ok := v["work"]; ok || !strings.Contains(v["prod"].Hint, "configured") || !strings.Contains(v["prod"].Hint, "profile work") {
		t.Fatalf("prod: %+v / %+v", v["prod"], v["work"])
	}
	if v["prod"].Label != "prod 123456789012" {
		t.Fatalf("label %q", v["prod"].Label)
	}
	// sso is claimed by the configured account dev through its profile key
	if _, ok := v["sso"]; ok || v["dev"].Hint != "configured · profile sso" {
		t.Fatalf("dev: %+v / %+v", v["dev"], v["sso"])
	}
	r := v["viarole"]
	if r.Label != "viarole 666666666666" || r.Hint != "profile viarole" || r.Needs == nil || r.Needs.Entry["profile"] != "viarole" || r.Needs.Entry["id"] != "666666666666" {
		t.Fatalf("viarole: %+v", r)
	}
	if !strings.Contains(r.Needs.Question, "Add account viarole (666666666666) to AWS settings, managed with profile viarole?") {
		t.Fatalf("question %q", r.Needs.Question)
	}
	b := v["broken"]
	// static keys, so it was tried automatically; it failed, and is not a risky one: no confirm
	if b.Label != "profile broken · account unknown, looked up when picked" || !b.Unresolved || b.Confirm != "" {
		t.Fatalf("broken: %+v", b)
	}
	for _, o := range opts {
		if strings.Contains(o.Label+o.Hint+o.Value, "SECRET") {
			t.Fatalf("secret in %+v", o)
		}
	}
}

func TestFieldOptionsProfileResolvedByItsOwnCredentials(t *testing.T) {
	st := fakes.NewSTS(optKey)
	st.Account = "777777777777"
	env := profileEnv(t, st, "[profile work]\nregion = us-east-1\n", optCreds, nil)
	opts, err := (&Module{}).FieldOptions(env, "account")
	if err != nil {
		t.Fatal(err)
	}
	if w := byValue(opts)["work"]; w.Label != "work 777777777777" || w.Needs == nil {
		t.Fatalf("work: %+v", w)
	}
}

func TestResolveOptionRetries(t *testing.T) {
	st := fakes.NewSTS(optKey)
	env := profileEnv(t, st, "", optCreds, nil)
	m := &Module{}
	o := module.FieldOption{Value: "broken", Unresolved: true}
	if _, err := m.ResolveOption(env, "account", o, false); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("err = %v", err)
	}
	got, err := m.ResolveOption(env, "account", module.FieldOption{Value: "work", Unresolved: true}, false)
	if err != nil || got.Unresolved || got.Needs == nil || got.Needs.Entry["id"] != "123456789012" {
		t.Fatalf("%+v, %v", got, err)
	}
}

func TestFieldOptionsNoFilesAndOtherField(t *testing.T) {
	st := fakes.NewSTS(optKey)
	env := profileEnv(t, st, "", "", nil)
	if opts, err := (&Module{}).FieldOptions(env, "account"); err != nil || len(opts) != 0 {
		t.Fatalf("%+v, %v", opts, err)
	}
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "missing"))
	if _, err := (&Module{}).FieldOptions(env, "actions"); err == nil {
		t.Fatal("a field without suggestions was accepted")
	}
}

// An account entry with a profile is managed with that profile's credentials.
func TestConnectUsesAccountProfile(t *testing.T) {
	st := fakes.NewSTS(optKey) // account 123456789012
	env := profileEnv(t, st, "", optCreds, nil)
	s := parseSettings(env.Config)
	acct := &account{Name: "w", ID: "123456789012", Profile: "work"}
	connectedHere(t, env, acct)
	c, err := connect(env, s, acct)
	if err != nil {
		t.Fatal(err) // the env key is unknown to the fake: only the profile's key works
	}
	cr, err := c.iam.Options().Credentials.Retrieve(env.Ctx)
	if err != nil || cr.AccessKeyID != optKey {
		t.Fatalf("credentials: %v %v", cr.AccessKeyID, err)
	}
	nope := &account{Name: "x", ID: "1", Profile: "nope"}
	connectedHere(t, env, nope)
	if _, err := connect(env, s, nope); err == nil {
		t.Fatal("a missing profile was accepted")
	}
}

// Blocker 1: a profile whose credentials reach another account must be refused,
// or roles would be created in the wrong account under the configured id.
func TestConnectRefusesProfileOfAnotherAccount(t *testing.T) {
	st := fakes.NewSTS(optKey) // the profile reaches 123456789012
	env := profileEnv(t, st, "", optCreds, nil)
	s := parseSettings(env.Config)
	sb := &account{Name: "sandbox", ID: "444444444444", Profile: "work"}
	connectedHere(t, env, sb)
	_, err := connect(env, s, sb)
	want := "profile work reaches account 123456789012, but modules.aws.accounts says 444444444444; fix the profile or the id"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

// A successful check is trusted for 5 minutes, then asked again: a profile
// re-pointed mid-session is caught.
func TestProfileAccountCheckExpires(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	old := profileClock
	profileClock = func() time.Time { return now }
	defer func() { profileClock = old }()
	st := fakes.NewSTS(optKey)
	env := profileEnv(t, st, "", optCreds, nil)
	s := parseSettings(env.Config)
	acct := &account{Name: "cached", ID: "123456789012", Profile: "work"}
	connectedHere(t, env, acct)
	if _, err := connect(env, s, acct); err != nil {
		t.Fatal(err)
	}
	st.Account = "999999999999" // the profile now reaches another account
	now = now.Add(profileVerifyTTL - time.Second)
	if _, err := connect(env, s, acct); err != nil {
		t.Fatalf("asked again inside the TTL: %v", err)
	}
	now = now.Add(2 * time.Second)
	if _, err := connect(env, s, acct); err == nil || !strings.Contains(err.Error(), "reaches account 999999999999") {
		t.Fatalf("after the TTL: %v", err)
	}
}

// Blocker 2: both keys is an error, in connect and in doctor's check.
func TestAccountWithProfileAndAdminRoleIsRefused(t *testing.T) {
	st := fakes.NewSTS(optKey)
	env := profileEnv(t, st, "", optCreds, []any{map[string]any{"name": "both", "id": "123456789012", "profile": "work", "admin_role_arn": "arn:aws:iam::123456789012:role/x"}})
	s := parseSettings(env.Config)
	if _, err := connect(env, s, &s.Accounts[0]); err == nil || !strings.Contains(err.Error(), "both profile and admin_role_arn") {
		t.Fatalf("connect: %v", err)
	}
	if _, err := (&Module{}).Check(env); err == nil || !strings.Contains(err.Error(), "both profile and admin_role_arn") {
		t.Fatalf("check: %v", err)
	}
}

func writeScript(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	p := filepath.Join(t.TempDir(), "cred.sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

// Blocker 3: opening the picker must not run credential_process, start an SSO
// login or contact anything for a profile that is not plain static keys.
func TestFieldOptionsDoesNotRunProfileCommands(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	script := writeScript(t, "touch "+marker+"\nprintf '{\"Version\":1,\"AccessKeyId\":\""+optKey+"\",\"SecretAccessKey\":\"x\"}'\n")
	cfg := "[profile proc]\ncredential_process = " + script + "\n\n" +
		"[profile legacy]\nsso_start_url = https://example.invalid/start\nsso_region = us-east-1\nsso_account_id = \nsso_role_name = r\n\n" +
		"[profile sess]\nsso_session = s\n\n" +
		"[profile web]\nweb_identity_token_file = /nonexistent\nrole_arn = arn:aws:iam::\n\n" +
		"[profile src]\ncredential_source = Ec2InstanceMetadata\n\n" +
		"[profile chained]\nsource_profile = work\n"
	creds := optCreds + "\n[mixed]\naws_access_key_id = AKIAOPERATORFAKE\naws_secret_access_key = x\n\n[chained]\naws_access_key_id = AKIAOPERATORFAKE\naws_secret_access_key = x\n"
	st := fakes.NewSTS(optKey)
	env := profileEnv(t, st, cfg+"\n[profile mixed]\ncredential_process = "+script+"\n", creds, nil)
	opts, err := (&Module{}).FieldOptions(env, "account")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("credential_process ran when the picker was opened")
	}
	v := byValue(opts)
	for _, n := range []string{"proc", "legacy", "sess", "web", "src", "chained", "mixed"} {
		o := v[n]
		want := "profile " + n + " · account unknown, looked up when picked"
		if o.Label != want || !o.Unresolved || o.Confirm != "Look up the account for profile "+n+"? This runs its credential_process / SSO login." {
			t.Fatalf("%s: %+v", n, o)
		}
	}
	// static keys without anything else still resolve on open
	if v["work"].Unresolved || v["work"].Needs == nil {
		t.Fatalf("work: %+v", v["work"])
	}
	// only after the user confirms does ResolveOption run it
	if _, err := (&Module{}).ResolveOption(env, "account", v["proc"], false); err == nil {
		t.Fatal("resolved a risky profile without consent")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the command ran without consent")
	}
	got, err := (&Module{}).ResolveOption(env, "account", v["proc"], true)
	if err != nil || got.Unresolved || got.Needs == nil || got.Needs.Entry["id"] != "123456789012" {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("credential_process did not run on resolve")
	}
}

// A credential_process that hangs does not hold the lookup past its timeout.
// (The SDK's credentials cache detaches the refresh from the caller's context,
// so the child itself is not killed; see the plan.)
func TestResolveOptionTimesOutHungCredentialProcess(t *testing.T) {
	script := writeScript(t, "exec sleep 3\n")
	st := fakes.NewSTS(optKey)
	env := profileEnv(t, st, "[profile slow]\ncredential_process = "+script+"\n", "", nil)
	old := profileResolveTimeout
	profileResolveTimeout = 400 * time.Millisecond
	defer func() { profileResolveTimeout = old }()
	start := time.Now()
	_, err := (&Module{}).ResolveOption(env, "account", module.FieldOption{Value: "slow", Unresolved: true, Confirm: "x"}, true)
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("err = %v after %s", err, time.Since(start))
	}
}

// Nit: sso_account_id wins over role_arn whatever the order in the file.
func TestProfilePrecedenceIsDeterministic(t *testing.T) {
	for _, cfg := range []string{
		"[profile p]\nsso_account_id = 555555555555\nrole_arn = arn:aws:iam::666666666666:role/r\n",
		"[profile p]\nrole_arn = arn:aws:iam::666666666666:role/r\nsso_account_id = 555555555555\n",
	} {
		st := fakes.NewSTS(optKey)
		env := profileEnv(t, st, cfg, "", nil)
		opts, _ := (&Module{}).FieldOptions(env, "account")
		if len(opts) != 1 || opts[0].Label != "p 555555555555" {
			t.Fatalf("%q: %+v", cfg, opts)
		}
	}
}

func TestCheckConfigEntry(t *testing.T) {
	m := &Module{}
	existing := []map[string]any{{"name": "prod", "id": "111111111111"}}
	ok := map[string]any{"name": "sandbox", "id": "444444444444", "profile": "sandbox"}
	if err := m.CheckConfigEntry("accounts", ok, existing); err != nil {
		t.Fatal(err)
	}
	for name, e := range map[string]map[string]any{
		"bad profile name": {"name": "x", "id": "444444444444", "profile": "a b; rm"},
		"bad account name": {"name": "x/y", "id": "444444444444", "profile": "x"},
		"bad id":           {"name": "x", "id": "44", "profile": "x"},
		"duplicate name":   {"name": "prod", "id": "444444444444", "profile": "x"},
		"duplicate id":     {"name": "other", "id": "111111111111", "profile": "x"},
		"both keys":        {"name": "x", "id": "444444444444", "profile": "x", "admin_role_arn": "arn:aws:iam::444444444444:role/r"},
	} {
		if err := m.CheckConfigEntry("accounts", e, existing); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := m.CheckConfigEntry("other", map[string]any{"profile": "a b"}, nil); err != nil {
		t.Fatal("another key was checked")
	}
}
