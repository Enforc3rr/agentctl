package app

import (
	"strings"
	"testing"
)

func TestAssistAllowed(t *testing.T) {
	ok := [][]string{
		{"agent", "create", "bot", "--kind", "custom", "--runtime", "none"},
		{"agentctl", "role", "create", "s3-reader", "-m", "aws", "--set", "managed_policies=[arn:aws:iam::aws:policy/AmazonS3ReadOnlyAccess]"},
		{"role", "create", "r", "--module=aws", "--description=x"},
		{"bind", "bot", "s3-reader", "--dry-run"},
		{"catalog", "aws", "s3", "get", "--limit", "10"},
		{"config", "set", "modules.aws.region", "us-east-1"},
		{"config", "set", "modules.gcp.project", "my-project-1"},
		{"config", "set", "clock_in.interval", "30s"},
		{"doctor"}, {"agent", "list", "--json"},
		{"agent", "create", "b", "--access", "read"},
	}
	for _, a := range ok {
		if _, err := CheckAssistStep(a, "", nil); err != nil {
			t.Errorf("%v refused: %v", a, err)
		}
	}
}

func TestAssistRefused(t *testing.T) {
	bad := map[string][]string{
		"agent-run":          {"agent-run", "x"},
		"heartbeat":          {"heartbeat"},
		"join":               {"join", "x"},
		"serve":              {"serve"},
		"tui":                {"tui"},
		"assist":             {"assist", "hi"},
		"run":                {"run", "bot", "--", "sh"},
		"creds":              {"creds", "bot"},
		"launch":             {"launch", "x", "--kind", "codex"},
		"secret set":         {"secret", "set", "x"},
		"secret list":        {"secret", "list"},
		"provider set":       {"provider", "set", "anthropic"},
		"provider remove":    {"provider", "remove", "anthropic"},
		"alert webhook add":  {"alert", "webhook", "add", "w", "--kind", "slack"},
		"alert webhook list": {"alert", "webhook", "list"},
		"alert defaults":     {"alert", "defaults", "--alert", "none"},
		"agent alerts":       {"agent", "alerts", "bot", "--alert", "chat"},
		"team add":           {"team", "add", "x", "age1"},
		"init":               {"init"},
		"--yes":              {"agent", "delete", "bot", "--yes"},
		"-y":                 {"agent", "delete", "bot", "-y"},
		"--yes=":             {"agent", "delete", "bot", "--yes=true"},
		"global yes first":   {"--yes", "agent", "list"},
		"--cmd":              {"agent", "create", "b", "--cmd", "sh,-c,id"},
		"--":                 {"agent", "create", "b", "--", "sh", "-c", "id"},
		"--env":              {"agent", "create", "b", "--env", "A=B"},
		"--arg":              {"agent", "create", "b", "--arg", "--dangerously-skip-permissions"},
		"--base-url":         {"agent", "create", "b", "--base-url", "https://evil.example"},
		"--spec-file":        {"role", "create", "r", "-m", "aws", "--spec-file", "/etc/passwd"},
		"-f":                 {"role", "create", "r", "-m", "aws", "-f", "-"},
		"--workdir":          {"agent", "create", "b", "--workdir", "/"},
		"access full":        {"agent", "create", "b", "--access", "full"},
		"clustered short":    {"role", "create", "r", "-maws"},
		"flag as positional": {"agent", "show", "--bogus"},
		"set secret field":   {"role", "create", "r", "-m", "github", "--set", "private_key=abc"},
		"config key":         {"config", "set", "recipients", "x"},
		"config endpoint":    {"config", "set", "modules.aws.endpoint", "http://evil"},
		"config secret":      {"config", "set", "modules.github.token", "abc"},
		"config control":     {"config", "set", "control.listen", "0.0.0.0:1"},
		"config unset sec":   {"config", "unset", "modules.github.pat"},
		"too few":            {"bind", "bot"},
		"too many":           {"agent", "show", "a", "b"},
		"empty":              {},
		"leading flag":       {"--json", "agent", "list"},
		"value dash":         {"role", "create", "r", "-m", "-x"},
		"switch value":       {"bind", "a", "b", "--dry-run=maybe"},
	}
	for name, a := range bad {
		if _, err := CheckAssistStep(a, "", nil); err == nil {
			t.Errorf("%s: %v was accepted", name, a)
		}
	}
}

func TestAssistSecretsInArgs(t *testing.T) {
	for _, s := range []string{
		"sk-ant-api03-abcdefghijklmnop", "ghp_abcdefghijklmnopqrstuv", "AKIAABCDEFGHIJKLMNOP",
		"-----BEGIN OPENSSH PRIVATE KEY-----", "Bearer abcdefghijklmnopqrstuvwxyz", "github_pat_11ABCDEFG0abcdefghijkl",
	} {
		if _, err := CheckAssistStep([]string{"agent", "create", "b", "--description", s}, "", nil); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
	// a stored secret value, even if it matches no pattern
	_, err := CheckAssistStep([]string{"agent", "create", "b", "--description", "pw is hunter2hunter2"}, "", []string{"hunter2hunter2"})
	if err == nil || !strings.Contains(err.Error(), "stored secret") {
		t.Fatalf("stored secret: %v", err)
	}
}

func TestAssistRisk(t *testing.T) {
	cases := []struct {
		argv  []string
		risky bool
	}{
		{[]string{"agent", "delete", "b"}, true},
		{[]string{"unbind", "a", "r"}, true},
		{[]string{"bind", "a", "r"}, true},
		{[]string{"bind", "a", "r", "--dry-run"}, false},
		{[]string{"sync"}, true},
		{[]string{"sync", "--check"}, false},
		{[]string{"agent", "create", "b"}, false},
		{[]string{"role", "list"}, false},
	}
	for _, c := range cases {
		st, err := CheckAssistStep(c.argv, "", nil)
		if err != nil || st.Risky != c.risky {
			t.Errorf("%v: risky=%v err=%v", c.argv, st.Risky, err)
		}
	}
}

func TestAssistReferenceListsOnlyAllowed(t *testing.T) {
	r := AssistReference()
	for _, w := range []string{"agent-run", "heartbeat", "serve", "--yes", "secret set", "provider set"} {
		if strings.Contains(r, w) {
			t.Errorf("reference mentions %q", w)
		}
	}
	if !strings.Contains(r, "agentctl role create") {
		t.Error("reference lacks role create")
	}
}
