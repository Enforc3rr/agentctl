package aws

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// accessAPI is the part of the IAM client the usage report needs, so tests
// can use a stub (moto does not implement these two calls).
type accessAPI interface {
	GenerateServiceLastAccessedDetails(ctx context.Context, in *iam.GenerateServiceLastAccessedDetailsInput, opts ...func(*iam.Options)) (*iam.GenerateServiceLastAccessedDetailsOutput, error)
	GetServiceLastAccessedDetails(ctx context.Context, in *iam.GetServiceLastAccessedDetailsInput, opts ...func(*iam.Options)) (*iam.GetServiceLastAccessedDetailsOutput, error)
}

const usageNote = "AWS tracks the last 400 days (action level: 400 days for S3, IAM, EC2 and Lambda management actions only); data can lag by about 4 hours"

// Timing of the report job; tests shorten them.
var (
	usagePoll    = time.Second
	usageTimeout = 60 * time.Second
)

// Usage reports, per service the role may call and per tracked action, when
// the binding's IAM role last used it (module.UsageReporter).
func (m *Module) Usage(env *module.Env, t module.Target) (*module.Usage, error) {
	arn := t.State["role_arn"]
	if arn == "" {
		return nil, errors.New("binding has no role_arn: run `agentctl bind` again")
	}
	c, _, err := connectForState(env, t)
	if err != nil {
		return nil, err
	}
	return roleUsage(ctxOf(env), c.iam, arn)
}

// roleUsage runs an IAM access report job for a role and waits for it.
func roleUsage(ctx context.Context, api accessAPI, roleARN string) (*module.Usage, error) {
	gen, err := api.GenerateServiceLastAccessedDetails(ctx, &iam.GenerateServiceLastAccessedDetailsInput{
		Arn:         sdk.String(roleARN),
		Granularity: iamtypes.AccessAdvisorUsageGranularityTypeActionLevel,
	})
	if err != nil {
		return nil, fmt.Errorf("generate service last accessed details: %w", err)
	}
	if gen == nil || gen.JobId == nil {
		return nil, errors.New("AWS returned no job id for the access report")
	}
	deadline := time.Now().Add(usageTimeout)
	var services []iamtypes.ServiceLastAccessed
	var marker *string
	for {
		out, err := api.GetServiceLastAccessedDetails(ctx, &iam.GetServiceLastAccessedDetailsInput{JobId: gen.JobId, Marker: marker})
		if err != nil {
			return nil, fmt.Errorf("get service last accessed details: %w", err)
		}
		switch out.JobStatus {
		case iamtypes.JobStatusTypeFailed:
			msg := "unknown error"
			if out.Error != nil {
				msg = sdk.ToString(out.Error.Message)
			}
			return nil, fmt.Errorf("AWS could not build the access report: %s", msg)
		case iamtypes.JobStatusTypeCompleted:
			services = append(services, out.ServicesLastAccessed...)
			if out.IsTruncated && out.Marker != nil {
				marker = out.Marker
				continue
			}
			return usageFrom(services), nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("the access report was not ready after %s: try again later", usageTimeout)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(usagePoll):
		}
	}
}

// usageFrom turns AWS's per-service answer into usage items: one per service
// namespace, then one per tracked action.
func usageFrom(services []iamtypes.ServiceLastAccessed) *module.Usage {
	u := &module.Usage{Note: usageNote}
	for _, s := range services {
		ns := sdk.ToString(s.ServiceNamespace)
		u.Items = append(u.Items, usageItem(ns, s.LastAuthenticated, s.LastAuthenticatedRegion))
		for _, a := range s.TrackedActionsLastAccessed {
			u.Items = append(u.Items, usageItem(ns+":"+sdk.ToString(a.ActionName), a.LastAccessedTime, a.LastAccessedRegion))
		}
	}
	sort.SliceStable(u.Items, func(i, j int) bool { return u.Items[i].Permission < u.Items[j].Permission })
	return u
}

func usageItem(perm string, last *time.Time, region *string) module.UsageItem {
	it := module.UsageItem{Permission: perm}
	if last == nil || last.IsZero() {
		return it
	}
	l := last.UTC()
	it.Used, it.LastUsed = true, &l
	if r := sdk.ToString(region); r != "" {
		it.Detail = "region " + r
	}
	return it
}
