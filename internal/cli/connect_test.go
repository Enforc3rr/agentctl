package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/fakes"
	"github.com/Enforc3rr/agentctl/internal/module"
	_ "github.com/Enforc3rr/agentctl/internal/modules/aws"
)

const connKey = "AKIACONNFAKE"

// awsSetup points the aws module at a fake STS and temp shared files.
func awsSetup(t *testing.T, config string) {
	t.Helper()
	setup(t)
	t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
	srv := httptest.NewServer(fakes.NewSTS(connKey))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	cf, kf := filepath.Join(dir, "config"), filepath.Join(dir, "credentials")
	creds := "[work]\naws_access_key_id = " + connKey + "\naws_secret_access_key = s3cr3tvalue\n"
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
	mustRun(t, "config", "set", "modules.aws.endpoint", srv.URL)
	mustRun(t, "config", "set", "modules.aws.region", "us-east-1")
}

func TestModuleConnectionsConnectDefaultDisconnect(t *testing.T) {
	awsSetup(t, "[profile sso]\nsso_account_id = 555555555555\nsso_start_url = https://x.invalid\n\n[profile proc]\ncredential_process = false\n")
	out, _, err := run(t, "module", "connections", "aws")
	if err != nil || !strings.Contains(out, "default") || !strings.Contains(out, "default credential chain") {
		t.Fatalf("legacy: %q %v", out, err)
	}
	if _, _, err := run(t, "module", "connections", "nosuch"); err == nil {
		t.Fatal("unknown module accepted")
	}

	// --pick, with the name after =
	out, _, err = run(t, "module", "connect", "aws", "--pick", "work=ops")
	if err != nil || !strings.Contains(out, "✓ ops: STS says account 123456789012") {
		t.Fatalf("connect: %q %v", out, err)
	}
	out, _, _ = run(t, "module", "connections", "aws")
	if !strings.Contains(out, "ops") || !strings.Contains(out, "123456789012") || strings.Contains(out, "★") {
		t.Fatalf("list: %s", out)
	}
	// connecting it again, or one that was not offered, is refused
	if _, _, err := run(t, "module", "connect", "aws", "--pick", "work=again"); err == nil || !strings.Contains(err.Error(), "already connected") {
		t.Fatalf("again: %v", err)
	}
	if _, _, err := run(t, "module", "connect", "aws", "--pick", "ghost"); err == nil {
		t.Fatal("ghost accepted")
	}
	// --yes never implies consent; --consent does
	_, _, err = run(t, "module", "connect", "aws", "--pick", "proc=p")
	if err == nil || !strings.Contains(err.Error(), "--consent proc") {
		t.Fatalf("consent: %v", err)
	}
	_, _, err = run(t, "module", "connect", "aws", "--pick", "proc=p", "--consent", "proc")
	if err != nil && strings.Contains(err.Error(), "consent needed") {
		t.Fatalf("--consent was not enough: %v", err)
	}
	// nothing to ask without a terminal
	if _, _, err := run(t, "module", "connect", "aws"); err == nil || !strings.Contains(err.Error(), "--pick") {
		t.Fatalf("no terminal: %v", err)
	}

	// default: none, set, show, json, clear
	out, _, _ = run(t, "module", "default", "aws")
	if !strings.Contains(out, "No default aws connection") {
		t.Fatalf("show: %q", out)
	}
	if _, _, err := run(t, "module", "default", "aws", "nope"); err == nil {
		t.Fatal("unknown connection became the default")
	}
	mustRun(t, "module", "default", "aws", "ops")
	out, _, _ = run(t, "module", "connections", "aws", "--json")
	var js []struct {
		Name    string `json:"name"`
		Default bool   `json:"default"`
	}
	if err := json.Unmarshal([]byte(out), &js); err != nil || len(js) != 1 || js[0].Name != "ops" || !js[0].Default {
		t.Fatalf("json: %s %v", out, err)
	}
	out, _, _ = run(t, "module", "connections", "aws")
	if !strings.Contains(out, "★") {
		t.Fatalf("star: %s", out)
	}
	out, _, _ = run(t, "module", "default", "aws")
	if !strings.Contains(out, "aws: ops") {
		t.Fatalf("show set: %q", out)
	}

	// a role is pinned to the default and keeps disconnect from running
	mustRun(t, "role", "create", "s3read", "-m", "aws", "--set", "actions=[s3:GetObject]")
	out, _, _ = run(t, "role", "show", "s3read")
	if !strings.Contains(out, "ops") {
		t.Fatalf("role not pinned: %s", out)
	}
	_, _, err = run(t, "module", "disconnect", "aws", "ops")
	if err == nil || !strings.Contains(err.Error(), "s3read") {
		t.Fatalf("disconnect while pinned: %v", err)
	}
	mustRun(t, "role", "delete", "s3read")
	if out, _, err = run(t, "module", "disconnect", "aws", "ops"); err != nil || !strings.Contains(out, "Disconnected ops") {
		t.Fatalf("disconnect: %q %v", out, err)
	}
	out, _, _ = run(t, "module", "default", "aws")
	if !strings.Contains(out, "No default") {
		t.Fatalf("default survived: %q", out)
	}
	mustRun(t, "module", "default", "aws", "--clear")
}

func TestConnectionFlagOverridesTheDefault(t *testing.T) {
	awsSetup(t, "")
	mustRun(t, "config", "set", "modules.aws.accounts", `[{name: prod, id: "111111111111", profile: work}, {name: dev, id: "222222222222", profile: work}]`)
	_, _, err := run(t, "role", "create", "r0", "-m", "aws", "--set", "actions=[s3:GetObject]")
	if err == nil || !strings.Contains(err.Error(), "pick one: agentctl module default aws NAME, or set account") {
		t.Fatalf("no default: %v", err)
	}
	mustRun(t, "module", "default", "aws", "prod")
	mustRun(t, "role", "create", "r1", "-m", "aws", "--set", "actions=[s3:GetObject]")
	mustRun(t, "--connection", "aws=dev", "role", "create", "r2", "-m", "aws", "--set", "actions=[s3:GetObject]")
	out1, _, _ := run(t, "role", "list", "--json")
	var roles []struct {
		Name string         `json:"name"`
		Spec map[string]any `json:"spec"`
	}
	if err := json.Unmarshal([]byte(out1), &roles); err != nil {
		t.Fatal(err, out1)
	}
	got := map[string]string{}
	for _, r := range roles {
		got[r.Name] = module.Str(r.Spec, "account")
	}
	if got["r1"] != "prod" || got["r2"] != "dev" {
		t.Fatalf("pins %v", got)
	}
	if _, _, err := run(t, "--connection", "aws=ghost", "role", "create", "r3", "-m", "aws", "--set", "actions=[s3:GetObject]"); err == nil {
		t.Fatal("unknown --connection accepted")
	}
	if _, _, err := run(t, "--connection", "bad", "module", "list"); err == nil || !strings.Contains(err.Error(), "MODULE=NAME") {
		t.Fatalf("bad flag: %v", err)
	}
}

func TestAskConnectNumberedList(t *testing.T) {
	step := &module.ConnectStep{Title: "Connect an AWS account", Hint: "profiles", Headers: []string{"Profile", "Account"},
		ManualLabel: "+ admin role", Manual: []module.Field{{Name: "name", Description: "name"}},
		Candidates: []module.ConnectCandidate{
			{ID: "a", Name: "a", Columns: []string{"a", "111111111111"}, Connected: true},
			{ID: "b", Name: "bee", Columns: []string{"b", "222222222222"}},
			{ID: "c", Name: "c", Columns: []string{"c", "?"}, Consent: true, Warning: "runs a program"},
		}}
	var out bytes.Buffer
	picks, _, consent, err := askConnect(bufio.NewReader(strings.NewReader("2,3\n\ny\nsee\n")), &out, step)
	if err != nil || picks["b"] != "bee" || picks["c"] != "see" || len(consent) != 1 || consent[0] != "c" {
		t.Fatalf("picks %v consent %v err %v\n%s", picks, consent, err, out.String())
	}
	for _, want := range []string{"1) a", "(connected)", "2) b", "3) c", "(runs a program or login: asks first)", "! runs a program", "m) + admin role"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q:\n%s", want, out.String())
		}
	}
	// no consent, no pick
	if _, _, _, err := askConnect(bufio.NewReader(strings.NewReader("3\nn\n")), &bytes.Buffer{}, step); err == nil || !strings.Contains(err.Error(), "consent") {
		t.Fatalf("declined consent: %v", err)
	}
	if _, _, _, err := askConnect(bufio.NewReader(strings.NewReader("1\n")), &bytes.Buffer{}, step); err == nil {
		t.Fatal("a connected candidate was picked")
	}
	if _, _, _, err := askConnect(bufio.NewReader(strings.NewReader("9\n")), &bytes.Buffer{}, step); err == nil {
		t.Fatal("out of range")
	}
	_, man, _, err := askConnect(bufio.NewReader(strings.NewReader("m\nprod\n")), &bytes.Buffer{}, step)
	if err != nil || man["name"] != "prod" {
		t.Fatalf("manual %v %v", man, err)
	}
	if _, _, _, err := askConnect(bufio.NewReader(strings.NewReader("\n")), &bytes.Buffer{}, step); err == nil {
		t.Fatal("empty line should cancel")
	}
}

func TestModuleWithoutConnectionsIsRefused(t *testing.T) {
	setup(t)
	t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
	for _, args := range [][]string{{"module", "connections", "nosuch"}, {"module", "connect", "nosuch", "--pick", "x"}, {"module", "default", "nosuch"}} {
		if _, _, err := run(t, args...); err == nil {
			t.Fatalf("%v accepted", args)
		}
	}
}

func TestConnectFailureIsShortAndVerboseShowsDetail(t *testing.T) {
	awsSetup(t, "[profile sso]\nsso_account_id = 555555555555\nsso_start_url = https://x.invalid\nsso_region = us-east-1\nsso_role_name = R\n")
	_, errOut, err := run(t, "module", "connect", "aws", "--pick", "sso=s")
	if err == nil || !strings.Contains(err.Error(), "SSO session expired or never started: run aws sso login --profile sso") {
		t.Fatalf("short error expected: %v", err)
	}
	if strings.Contains(errOut, "detail:") || strings.Contains(err.Error(), "get-caller-identity") {
		t.Fatalf("detail shown without --verbose: %q %v", errOut, err)
	}
	_, errOut, err = run(t, "module", "connect", "aws", "--pick", "sso=s", "--verbose")
	if err == nil || !strings.Contains(errOut, "detail:") || strings.Contains(errOut, "s3cr3tvalue") {
		t.Fatalf("--verbose: %q %v", errOut, err)
	}
}
