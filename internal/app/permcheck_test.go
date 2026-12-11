package app

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/module"
)

func perms(kind string, ids ...string) []module.Permission {
	var out []module.Permission
	for _, id := range ids {
		out = append(out, module.Permission{ID: id, Kind: kind})
	}
	return out
}

func unknownIDs(u []UnknownPermission) []string {
	var out []string
	for _, x := range u {
		out = append(out, x.ID)
	}
	return out
}

func TestCheckIDsExactAndGlob(t *testing.T) {
	cat := perms("action", "s3:GetObject", "s3:GetBucketAcl", "s3:PutObject", "ec2:DescribeInstances")
	got := checkIDs("aws", []string{"s3:GetObject", "s3:Get*", "s3:*", "*", "ec2:Describe*", "sqs:*", "s3:GetObjekt"}, cat)
	if want := []string{"sqs:*", "s3:GetObjekt"}; !reflect.DeepEqual(unknownIDs(got), want) {
		t.Fatalf("unknown = %v, want %v", unknownIDs(got), want)
	}
}

func TestCheckIDsCaseRules(t *testing.T) {
	cat := perms("action", "s3:GetObject")
	if got := checkIDs("aws", []string{"S3:getobject", "s3:getobj*"}, cat); len(got) != 0 {
		t.Fatalf("aws should ignore case: %v", got)
	}
	gcp := perms("role", "roles/viewer")
	if got := checkIDs("gcp", []string{"roles/Viewer"}, gcp); len(got) != 1 {
		t.Fatalf("gcp ids are case-sensitive: %v", got)
	}
}

func TestCheckIDsAWSKindsAreSeparate(t *testing.T) {
	// Only actions loaded (managed policies unavailable): ARNs cannot be judged.
	cat := perms("action", "s3:GetObject")
	if got := checkIDs("aws", []string{"arn:aws:iam::aws:policy/Nope"}, cat); len(got) != 0 {
		t.Fatalf("ARN judged without a policy catalogue: %v", got)
	}
	cat = append(cat, perms("policy", "arn:aws:iam::aws:policy/ReadOnlyAccess")...)
	got := checkIDs("aws", []string{"arn:aws:iam::aws:policy/ReadOnlyAcces", "s3:GetObject"}, cat)
	if len(got) != 1 || got[0].Suggestions[0] != "arn:aws:iam::aws:policy/ReadOnlyAccess" {
		t.Fatalf("got %+v", got)
	}
}

func TestSuggestions(t *testing.T) {
	cat := perms("action", "s3:GetObject", "s3:GetObjectAcl", "s3:GetObjectTagging", "s3:PutObject", "ec2:GetObject", "iam:CreateUser")
	got := suggest("s3:GetObjekt", poolIDs(cat))
	if len(got) == 0 || got[0] != "s3:GetObject" || len(got) > 3 {
		t.Fatalf("suggest = %v", got)
	}
	if got := suggest("totally-unrelated-thing", poolIDs(cat)); len(got) != 0 {
		t.Fatalf("far id got suggestions: %v", got)
	}
	u := UnknownPermission{ID: "s3:GetObjekt", Suggestions: []string{"s3:GetObject"}}
	if want := `unknown permission "s3:GetObjekt" (did you mean s3:GetObject?)`; u.Describe() != want {
		t.Fatalf("describe = %q", u.Describe())
	}
}

func poolIDs(p []module.Permission) []string {
	var out []string
	for _, x := range p {
		out = append(out, x.ID)
	}
	return out
}

func TestLevenshtein(t *testing.T) {
	for _, c := range []struct {
		a, b string
		d    int
	}{{"", "abc", 3}, {"kitten", "sitting", 3}, {"same", "same", 0}, {"ab", "ba", 2}} {
		if got := levenshtein(c.a, c.b); got != c.d {
			t.Errorf("levenshtein(%q,%q) = %d, want %d", c.a, c.b, got, c.d)
		}
	}
}

func TestCheckPermissionsViaModule(t *testing.T) {
	a := newApp(t)
	got, err := a.CheckPermissions("fake", map[string]any{"perms": []any{"read", "wirte"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "wirte" || !strings.Contains(strings.Join(got[0].Suggestions, ","), "write") {
		t.Fatalf("got %+v", got)
	}
	if _, err := a.CheckPermissions("nope", nil); err == nil {
		t.Fatal("unknown module accepted")
	}
}
