package aws

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

const (
	readOnlyARN = "arn:aws:iam::aws:policy/ReadOnlyAccess"
	viewOnlyARN = "arn:aws:iam::aws:policy/job-function/ViewOnlyAccess"
)

// Flow is the AWS part of the AI panel (module.Flower): the account (the
// same picker as the role builder, with its consent rules), then how much
// access.
func (m *Module) Flow(*module.Env) (module.Flow, error) {
	return module.Flow{
		Questions: []module.FlowQuestion{
			{ID: "account", Prompt: "Which AWS account?", Kind: module.QuestionChoice, OptionsField: "account", AllowOther: true,
				Hint: "from agentctl settings and your local AWS profiles"},
			{ID: "level", Prompt: "How much should it be able to see?", Kind: module.QuestionChoice, Required: true, Options: []module.FlowOption{
				{Value: "all", Label: "Read everything", Hint: "ReadOnlyAccess",
					Warning: "ReadOnlyAccess can read your data: S3 objects, DynamoDB items, logs, and also Lambda environment variables, SSM parameters and more."},
				{Value: "view", Label: "Settings only", Hint: "ViewOnlyAccess: list and describe, far less data"},
				{Value: "services", Label: "Specific services", Hint: "list and describe in the services you name"},
				{Value: "buckets", Label: "Specific S3 buckets", Hint: "read objects in the buckets you name"},
			}},
			{ID: "services", Prompt: "Which services?", Kind: module.QuestionText, Required: true, DependsOn: "level", DependsValue: "services",
				Hint: "comma separated, e.g. ec2, eks, rds"},
			{ID: "buckets", Prompt: "Which S3 buckets?", Kind: module.QuestionText, Required: true, DependsOn: "level", DependsValue: "buckets",
				Hint: "bucket names, comma separated"},
		},
		Presets: []string{"aws-read-all", "aws-view-only"},
	}, nil
}

func services(a map[string]string) []string {
	var out []string
	for _, s := range module.AnswerSet(a, "services") {
		out = append(out, strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s), ":*")))
	}
	return out
}

func bucketARNs(buckets []string) []string {
	var out []string
	for _, b := range buckets {
		out = append(out, "arn:aws:s3:::"+b, "arn:aws:s3:::"+b+"/*")
	}
	return out
}

// BuildRole proposes the role for the answers.
func (m *Module) BuildRole(_ *module.Env, a map[string]string) (*module.RoleDraft, error) {
	acct := strings.TrimSpace(a["account"])
	spec := map[string]any{}
	if acct != "" {
		spec["account"] = acct
	}
	where := "AWS"
	if acct != "" {
		where += " " + acct
	}
	d := &module.RoleDraft{Spec: spec}
	switch a["level"] {
	case "all":
		spec["managed_policies"] = []any{readOnlyARN}
		d.Name, d.Summary = module.RoleName("aws", acct, "read-all"), where+" · ReadOnlyAccess (managed policy)"
		d.Description = "read everything in " + where + " (ReadOnlyAccess)"
	case "view":
		spec["managed_policies"] = []any{viewOnlyARN}
		d.Name, d.Summary = module.RoleName("aws", acct, "view-only"), where+" · ViewOnlyAccess (managed policy)"
		d.Description = "view settings in " + where + " (ViewOnlyAccess)"
	case "services":
		svcs := services(a)
		if len(svcs) == 0 {
			return nil, fmt.Errorf("name at least one service")
		}
		var acts []any
		for _, s := range svcs {
			acts = append(acts, s+":Describe*", s+":List*")
		}
		spec["actions"] = acts
		d.Name, d.Summary = module.RoleName(append([]string{"aws", acct}, append(svcs, "read")...)...), where+" · list and describe "+strings.Join(svcs, ", ")
		d.Description = "list and describe " + strings.Join(svcs, ", ") + " in " + where
	case "buckets":
		bs := module.AnswerSet(a, "buckets")
		if len(bs) == 0 {
			return nil, fmt.Errorf("name at least one bucket")
		}
		spec["actions"] = []any{"s3:GetObject", "s3:ListBucket", "s3:GetBucketLocation"}
		var res []any
		for _, r := range bucketARNs(bs) {
			res = append(res, r)
		}
		spec["resources"] = res
		d.Name, d.Summary = module.RoleName(append([]string{"s3", acct}, append(bs, "read")...)...), where+" · read S3 "+strings.Join(bs, ", ")
		d.Description = "read objects in S3 " + strings.Join(bs, ", ") + " (" + where + ")"
	default:
		return nil, fmt.Errorf("unknown access level %q", a["level"])
	}
	return d, nil
}

// MatchRoles finds existing AWS roles that grant what the answers say, no
// more and no less.
func (m *Module) MatchRoles(_ *module.Env, a map[string]string, roles []*model.Role) ([]module.RoleMatch, error) {
	acct := strings.TrimSpace(a["account"])
	var out []module.RoleMatch
	for _, r := range roles {
		if !strings.EqualFold(module.Str(r.Spec, "account"), acct) {
			continue
		}
		managed, acts, res := module.StrList(r.Spec, "managed_policies"), module.StrList(r.Spec, "actions"), module.StrList(r.Spec, "resources")
		noStmt := len(module.Maps(r.Spec, "statements")) == 0
		if !noStmt {
			continue
		}
		reason := ""
		switch a["level"] {
		case "all":
			if len(acts) == 0 && module.SameSet(managed, []string{readOnlyARN}) {
				reason = "ReadOnlyAccess on the account"
			}
		case "view":
			if len(acts) == 0 && module.SameSet(managed, []string{viewOnlyARN}) {
				reason = "ViewOnlyAccess on the account"
			}
		case "services":
			svcs := services(a)
			have := map[string]bool{}
			ok := len(managed) == 0 && len(acts) > 0
			for _, x := range acts {
				svc, _, _ := strings.Cut(strings.ToLower(x), ":")
				have[svc] = true
				ok = ok && contains(svcs, svc)
			}
			for _, s := range svcs {
				ok = ok && have[s]
			}
			if ok {
				reason = "only " + strings.Join(sortedKeys(have), ", ")
			}
		case "buckets":
			bs := module.AnswerSet(a, "buckets")
			if len(managed) == 0 && len(acts) > 0 && module.SameSet(res, bucketARNs(bs)) {
				allS3 := true
				for _, x := range acts {
					allS3 = allS3 && strings.HasPrefix(strings.ToLower(x), "s3:")
				}
				if allS3 {
					reason = "only " + plural(len(bs), "bucket") + ": " + strings.Join(bs, ", ")
				}
			}
		}
		if reason != "" {
			out = append(out, module.RoleMatch{Role: r.Name, Reason: reason})
		}
	}
	return out, nil
}

func plural(n int, w string) string {
	if n == 1 {
		return "one " + w
	}
	return fmt.Sprintf("%d %ss", n, w)
}

func sortedKeys(m map[string]bool) []string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}
