package aws

import (
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

func TestFlowBuildAndMatch(t *testing.T) {
	m := &Module{}
	var _ module.Flower = m
	fl, err := m.Flow(nil)
	if err != nil || len(fl.Questions) != 4 || fl.Questions[0].OptionsField != "account" || fl.Questions[2].DependsValue != "services" {
		t.Fatalf("flow %+v %v", fl, err)
	}
	d, err := m.BuildRole(nil, map[string]string{"account": "prod", "level": "all"})
	if err != nil || d.Name != "aws-prod-read-all" || module.Str(d.Spec, "account") != "prod" || module.StrList(d.Spec, "managed_policies")[0] != readOnlyARN {
		t.Fatalf("draft %+v %v", d, err)
	}
	d, err = m.BuildRole(nil, map[string]string{"level": "buckets", "buckets": "logs, data"})
	if err != nil || !strings.HasPrefix(d.Name, "s3-logs-data") || len(module.StrList(d.Spec, "resources")) != 4 {
		t.Fatalf("draft %+v %v", d, err)
	}
	if _, err := m.BuildRole(nil, map[string]string{"level": "services"}); err == nil {
		t.Fatal("no services")
	}
	roles := []*model.Role{
		{Name: "one-bucket", Spec: map[string]any{"account": "prod", "actions": []any{"s3:GetObject", "s3:ListBucket"}, "resources": []any{"arn:aws:s3:::logs", "arn:aws:s3:::logs/*"}}},
		{Name: "all-buckets", Spec: map[string]any{"account": "prod", "actions": []any{"s3:GetObject"}, "resources": []any{"*"}}},
		{Name: "ro", Spec: map[string]any{"account": "prod", "managed_policies": []any{readOnlyARN}}},
		{Name: "ro-other", Spec: map[string]any{"account": "dev", "managed_policies": []any{readOnlyARN}}},
		{Name: "ec2", Spec: map[string]any{"account": "prod", "actions": []any{"ec2:Describe*", "ec2:List*"}}},
	}
	for _, c := range []struct {
		a    map[string]string
		want string
		why  string
	}{
		{map[string]string{"account": "prod", "level": "buckets", "buckets": "logs"}, "one-bucket", "only one bucket"},
		{map[string]string{"account": "prod", "level": "all"}, "ro", "ReadOnlyAccess"},
		{map[string]string{"account": "prod", "level": "services", "services": "ec2"}, "ec2", "only ec2"},
	} {
		got, err := m.MatchRoles(nil, c.a, roles)
		if err != nil || len(got) != 1 || got[0].Role != c.want || !strings.Contains(got[0].Reason, c.why) {
			t.Errorf("%v: got %+v %v", c.a, got, err)
		}
	}
	if got, _ := m.MatchRoles(nil, map[string]string{"account": "prod", "level": "view"}, roles); len(got) != 0 {
		t.Fatalf("view matched %+v", got)
	}
}
