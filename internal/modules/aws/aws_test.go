package aws

import (
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/module"
)

func TestRoleNameFitsIAMLimit(t *testing.T) {
	n := RoleName("agentctl-", "agent-a", "s3-reader")
	if n != "agentctl-agent-a--s3-reader" {
		t.Fatalf("got %q", n)
	}
	long := RoleName("agentctl-", strings.Repeat("a", 40), strings.Repeat("b", 40))
	if len(long) > 64 {
		t.Fatalf("name too long: %d", len(long))
	}
	if long != RoleName("agentctl-", strings.Repeat("a", 40), strings.Repeat("b", 40)) {
		t.Fatal("name not deterministic")
	}
}

func TestInlinePolicyAndDescribe(t *testing.T) {
	if InlinePolicy(nil, nil, nil) != "" {
		t.Fatal("empty spec should give empty policy")
	}
	doc := InlinePolicy([]string{"s3:GetObject"}, nil, []map[string]any{{"Effect": "Deny", "Action": "s3:DeleteObject", "Resource": "*"}})
	lines := DescribePolicy(doc)
	want := []string{"allow s3:GetObject on *", "deny s3:DeleteObject on *"}
	if strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v", lines)
	}
	enc := strings.NewReplacer("{", "%7B", "}", "%7D", "\"", "%22", ":", "%3A", ",", "%2C", "[", "%5B", "]", "%5D").Replace(doc)
	if !SamePolicy(doc, enc) {
		t.Fatal("url-encoded document should compare equal")
	}
	if SamePolicy(doc, InlinePolicy([]string{"s3:PutObject"}, nil, nil)) {
		t.Fatal("different policies compare equal")
	}
}

func TestParsePolicyJS(t *testing.T) {
	js := `app.PolicyEditorConfig={"conditionOperators":[],"serviceMap":{"Amazon S3":{"StringPrefix":"s3","Actions":["GetObject","PutObject"]},"AWS STS":{"StringPrefix":"sts","Actions":["AssumeRole"]}}}`
	perms, err := ParsePolicyJS([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	if len(perms) != 3 || perms[0].ID != "s3:GetObject" || perms[0].Title != "Amazon S3" || perms[2].ID != "sts:AssumeRole" {
		t.Fatalf("got %+v", perms)
	}
	if f := module.Filter(perms, "s3 put"); len(f) != 1 || f[0].ID != "s3:PutObject" {
		t.Fatalf("filter got %+v", f)
	}
	if _, err := ParsePolicyJS([]byte("garbage")); err == nil {
		t.Fatal("want error")
	}
}

func TestValidateRole(t *testing.T) {
	m := &Module{}
	env := &module.Env{Config: map[string]any{"accounts": []any{
		map[string]any{"name": "prod", "id": "111111111111"},
		map[string]any{"name": "dev", "id": "222222222222"},
	}}}
	cases := []struct {
		spec map[string]any
		ok   bool
	}{
		{map[string]any{"account": "prod", "actions": []any{"s3:GetObject", "ec2:Describe*"}}, true},
		{map[string]any{"account": "222222222222", "managed_policies": []any{"arn:aws:iam::aws:policy/ReadOnlyAccess"}}, true},
		{map[string]any{"actions": []any{"s3:GetObject"}}, false},                         // account ambiguous
		{map[string]any{"account": "prod"}, false},                                        // nothing granted
		{map[string]any{"account": "prod", "actions": []any{"GetObject"}}, false},         // bad action
		{map[string]any{"account": "nope", "actions": []any{"s3:GetObject"}}, false},      // unknown account
		{map[string]any{"account": "prod", "managed_policies": []any{"ReadOnly"}}, false}, // not an ARN
		{map[string]any{"account": "prod", "actions": []any{"s3:*"}, "session_seconds": 60}, false},
		{map[string]any{"account": "prod", "statements": []any{map[string]any{"Effect": "Allow", "Action": "s3:*", "Resource": "*"}}}, true},
		{map[string]any{"account": "prod", "statements": []any{map[string]any{"Action": "s3:*"}}}, false},
	}
	for i, c := range cases {
		err := m.ValidateRole(env, c.spec)
		if (err == nil) != c.ok {
			t.Errorf("case %d: ok=%v err=%v", i, c.ok, err)
		}
	}
	// No accounts configured: operator's own account, account optional.
	if err := m.ValidateRole(&module.Env{Config: map[string]any{}}, map[string]any{"actions": []any{"s3:GetObject"}}); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsDefaults(t *testing.T) {
	s := parseSettings(map[string]any{})
	if s.Region != "us-east-1" || s.Prefix != "agentctl-" || s.MaxSession != 3600 {
		t.Fatalf("%+v", s)
	}
	s = parseSettings(map[string]any{"role_prefix": ""})
	if s.Prefix != "" {
		t.Fatal("explicit empty prefix should be kept")
	}
}
