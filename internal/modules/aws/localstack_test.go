package aws

import (
	"context"
	"os"
	"strings"
	"testing"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// Run with: AGENTCTL_E2E_LOCALSTACK=1 AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test go test ./internal/modules/aws/ -run LocalStack
// against an AWS emulator on port 4566: `docker run -p 4566:5000 motoserver/moto`
// (LocalStack images since 2026 need a license token; older community tags also work).
func TestLocalStackLifecycle(t *testing.T) {
	if os.Getenv("AGENTCTL_E2E_LOCALSTACK") != "1" {
		t.Skip("set AGENTCTL_E2E_LOCALSTACK=1 to run against LocalStack")
	}
	endpoint := os.Getenv("AGENTCTL_LOCALSTACK_ENDPOINT")
	if endpoint == "" {
		endpoint = "http://127.0.0.1:4566"
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	ctx := context.Background()
	env := &module.Env{Ctx: ctx, CacheDir: t.TempDir(), Config: map[string]any{"endpoint": endpoint, "region": "us-east-1"}}
	m := &Module{}
	agent := &model.Agent{ID: "ag_e2e00001", Name: "e2e-agent"}
	role := &model.Role{ID: "ro_e2e00001", Name: "s3-reader", Module: "aws", Spec: map[string]any{
		"managed_policies": []any{"arn:aws:iam::aws:policy/ReadOnlyAccess"},
		"actions":          []any{"s3:GetObject"},
		"resources":        []any{"arn:aws:s3:::bucket/*"},
	}}
	if err := m.ValidateRole(env, role.Spec); err != nil {
		t.Fatal(err)
	}
	tgt := module.Target{Agent: agent, Role: role}
	// Clean up any leftover from a previous run.
	_, _ = m.Unbind(env, module.Target{Agent: agent, Role: role, State: map[string]string{"role_name": RoleName("agentctl-", agent.Name, role.Name)}}, false)

	plan, _, err := m.Bind(env, tgt, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 3 || plan[0].Op != "create" {
		t.Fatalf("dry-run plan: %+v", plan)
	}
	c, err := connect(env, parseSettings(env.Config), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.iam.GetRole(ctx, &iam.GetRoleInput{RoleName: sdk.String(RoleName("agentctl-", agent.Name, role.Name))}); err == nil {
		t.Fatal("dry run created the role")
	}

	ch, state, err := m.Bind(env, tgt, false)
	if err != nil {
		t.Fatal(err)
	}
	if state["role_arn"] == "" || state["account_id"] == "" {
		t.Fatalf("state %+v (changes %+v)", state, ch)
	}
	tgt.State = state

	// Idempotent: second bind is all noop.
	ch, _, err = m.Bind(env, tgt, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range ch {
		if x.Op != "noop" {
			t.Fatalf("re-bind should be noop, got %+v", ch)
		}
	}

	eff, err := m.Effective(env, tgt)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(eff, "\n")
	if !strings.Contains(joined, "policy arn:aws:iam::aws:policy/ReadOnlyAccess") || !strings.Contains(joined, "allow s3:GetObject on arn:aws:s3:::bucket/*") {
		t.Fatalf("effective: %s", joined)
	}

	creds, err := m.Credentials(env, tgt)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(creds.Files["aws-credentials"], "aws_session_token") || creds.Env["AWS_PROFILE"] != "s3-reader" || creds.Expires == nil {
		t.Fatalf("creds %+v", creds)
	}

	// Spec change: drop the managed policy, drop actions -> detach + delete inline.
	role.Spec = map[string]any{"statements": []any{map[string]any{"Effect": "Allow", "Action": "sqs:SendMessage", "Resource": "*"}}}
	ch, state, err = m.Bind(env, tgt, false)
	if err != nil {
		t.Fatal(err)
	}
	ops := map[string]bool{}
	for _, x := range ch {
		ops[x.Op] = true
	}
	if !ops["detach"] || !ops["update"] {
		t.Fatalf("sync changes %+v", ch)
	}
	tgt.State = state

	// Adopt by another agent: tags update.
	other := &model.Agent{ID: "ag_e2e00002", Name: "e2e-other"}
	ch, _, err = m.Bind(env, module.Target{Agent: other, Role: role, State: state}, false)
	if err != nil {
		t.Fatal(err)
	}
	if ch[0].Op != "update" || !strings.Contains(ch[0].Detail, "e2e-other") {
		t.Fatalf("adopt changes %+v", ch)
	}

	ch, err = m.Unbind(env, tgt, false)
	if err != nil {
		t.Fatal(err)
	}
	if ch[len(ch)-1].Op != "delete" {
		t.Fatalf("unbind %+v", ch)
	}
	if _, err := c.iam.GetRole(ctx, &iam.GetRoleInput{RoleName: sdk.String(state["role_name"])}); !notFound(err) {
		t.Fatalf("role still exists: %v", err)
	}
	ch, err = m.Unbind(env, tgt, false)
	if err != nil || len(ch) != 1 || ch[0].Op != "noop" {
		t.Fatalf("second unbind %+v %v", ch, err)
	}

	cat, err := m.Catalog(env, "ReadOnlyAccess")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("catalog hits for ReadOnlyAccess: %d", len(cat))
}
