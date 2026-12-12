package aws

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"

	"github.com/Enforc3rr/agentctl/internal/module"
)

const s3ro = "arn:aws:iam::aws:policy/AmazonS3ReadOnlyAccess"

func TestEditAddRemove(t *testing.T) {
	m := &Module{}
	spec := map[string]any{"account": "prod", "actions": []any{"s3:GetObject"}}
	got, err := m.AddPermissions(spec, []string{"s3:ListBucket", "s3:GetObject", s3ro, "s3:ListBucket"})
	if err != nil {
		t.Fatal(err)
	}
	if a := module.StrList(got, "actions"); !reflect.DeepEqual(a, []string{"s3:GetObject", "s3:ListBucket"}) {
		t.Fatalf("actions = %v", a)
	}
	if p := module.StrList(got, "managed_policies"); !reflect.DeepEqual(p, []string{s3ro}) {
		t.Fatalf("policies = %v", p)
	}
	if got["account"] != "prod" || len(module.StrList(spec, "actions")) != 1 || spec["managed_policies"] != nil {
		t.Fatalf("input mutated or key lost: %v", spec)
	}
	got, err = m.RemovePermissions(got, []string{"s3:GetObject", s3ro})
	if err != nil {
		t.Fatal(err)
	}
	if a := module.StrList(got, "actions"); !reflect.DeepEqual(a, []string{"s3:ListBucket"}) {
		t.Fatalf("actions = %v", a)
	}
	if _, ok := got["managed_policies"]; ok {
		t.Fatalf("empty managed_policies kept: %v", got)
	}
	if _, err := m.RemovePermissions(got, []string{"s3:PutObject"}); err == nil || !strings.Contains(err.Error(), "s3:PutObject is not in this role") {
		t.Fatalf("remove absent: %v", err)
	}
	if _, err := m.AddPermissions(got, []string{"not an action"}); err == nil {
		t.Fatal("bad id accepted")
	}
}

// stubAccess answers the two IAM access report calls from canned data.
type stubAccess struct {
	polls    int
	readyAt  int // GetServiceLastAccessedDetails completes on this call
	status   iamtypes.JobStatusType
	services []iamtypes.ServiceLastAccessed
	genErr   error
}

func (s *stubAccess) GenerateServiceLastAccessedDetails(_ context.Context, in *iam.GenerateServiceLastAccessedDetailsInput, _ ...func(*iam.Options)) (*iam.GenerateServiceLastAccessedDetailsOutput, error) {
	if s.genErr != nil {
		return nil, s.genErr
	}
	if in.Granularity != iamtypes.AccessAdvisorUsageGranularityTypeActionLevel || sdk.ToString(in.Arn) != "arn:aws:iam::1:role/r" {
		return nil, errors.New("unexpected input")
	}
	return &iam.GenerateServiceLastAccessedDetailsOutput{JobId: sdk.String("job1")}, nil
}

func (s *stubAccess) GetServiceLastAccessedDetails(_ context.Context, in *iam.GetServiceLastAccessedDetailsInput, _ ...func(*iam.Options)) (*iam.GetServiceLastAccessedDetailsOutput, error) {
	s.polls++
	if sdk.ToString(in.JobId) != "job1" {
		return nil, errors.New("wrong job")
	}
	if s.status == iamtypes.JobStatusTypeFailed {
		return &iam.GetServiceLastAccessedDetailsOutput{JobStatus: s.status, Error: &iamtypes.ErrorDetails{Message: sdk.String("access denied")}}, nil
	}
	if s.polls < s.readyAt {
		return &iam.GetServiceLastAccessedDetailsOutput{JobStatus: iamtypes.JobStatusTypeInProgress}, nil
	}
	return &iam.GetServiceLastAccessedDetailsOutput{JobStatus: iamtypes.JobStatusTypeCompleted, ServicesLastAccessed: s.services}, nil
}

func TestRoleUsage(t *testing.T) {
	usagePoll = time.Millisecond
	t.Cleanup(func() { usagePoll = time.Second })
	last := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	stub := &stubAccess{readyAt: 3, services: []iamtypes.ServiceLastAccessed{
		{ServiceNamespace: sdk.String("s3"), LastAuthenticated: &last, LastAuthenticatedRegion: sdk.String("us-east-1"),
			TrackedActionsLastAccessed: []iamtypes.TrackedActionLastAccessed{
				{ActionName: sdk.String("PutObject"), LastAccessedTime: &last},
				{ActionName: sdk.String("DeleteObject")},
			}},
		{ServiceNamespace: sdk.String("ec2")},
	}}
	u, err := roleUsage(context.Background(), stub, "arn:aws:iam::1:role/r")
	if err != nil {
		t.Fatal(err)
	}
	if stub.polls != 3 {
		t.Fatalf("polls = %d", stub.polls)
	}
	type row struct {
		perm string
		used bool
	}
	var got []row
	for _, it := range u.Items {
		got = append(got, row{it.Permission, it.Used})
	}
	want := []row{{"ec2", false}, {"s3", true}, {"s3:DeleteObject", false}, {"s3:PutObject", true}}
	if !reflect.DeepEqual(got, want) || !strings.Contains(u.Note, "400 days") {
		t.Fatalf("items = %+v, note %q", u.Items, u.Note)
	}
	if it := u.Items[1]; it.LastUsed == nil || !it.LastUsed.Equal(last) || it.Detail != "region us-east-1" {
		t.Fatalf("s3 item = %+v", it)
	}
}

func TestRoleUsageErrors(t *testing.T) {
	ctx := context.Background()
	if _, err := roleUsage(ctx, &stubAccess{genErr: errors.New("nope")}, "arn:aws:iam::1:role/r"); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("generate error: %v", err)
	}
	if _, err := roleUsage(ctx, &stubAccess{status: iamtypes.JobStatusTypeFailed}, "arn:aws:iam::1:role/r"); err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("failed job: %v", err)
	}
	// A job that never completes stops at the timeout.
	usagePoll, usageTimeout = time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { usagePoll, usageTimeout = time.Second, 60*time.Second })
	if _, err := roleUsage(ctx, &stubAccess{readyAt: 1 << 30}, "arn:aws:iam::1:role/r"); err == nil || !strings.Contains(err.Error(), "not ready") {
		t.Fatalf("timeout: %v", err)
	}
	// A cancelled context stops the wait.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	usageTimeout = time.Minute
	if _, err := roleUsage(cctx, &stubAccess{readyAt: 1 << 30}, "arn:aws:iam::1:role/r"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

func TestUsageNeedsRoleARN(t *testing.T) {
	m := &Module{}
	_, err := m.Usage(&module.Env{Ctx: context.Background()}, module.Target{State: map[string]string{}})
	if err == nil || !strings.Contains(err.Error(), "role_arn") {
		t.Fatalf("err = %v", err)
	}
}

func TestEditActionsCaseInsensitive(t *testing.T) {
	m := &Module{}
	spec := map[string]any{"account": "123456789012", "actions": []any{"s3:GetObject"}}
	got, err := m.AddPermissions(spec, []string{"S3:GetObject", "s3:PutObject"})
	if err != nil {
		t.Fatal(err)
	}
	if acts := module.StrList(got, "actions"); len(acts) != 2 || acts[0] != "s3:GetObject" {
		t.Fatalf("duplicate by case or spelling changed: %v", acts)
	}
	got, err = m.RemovePermissions(got, []string{"S3:GETOBJECT"})
	if err != nil {
		t.Fatalf("remove with other case: %v", err)
	}
	if acts := module.StrList(got, "actions"); len(acts) != 1 || acts[0] != "s3:PutObject" {
		t.Fatalf("after remove: %v", acts)
	}
}
