// Package aws is the built-in AWS module: one IAM role per agent per role,
// in any account of an AWS Organization, with STS credentials. Entry point:
// Module (module.Module), registered from init; policy.go builds the policy
// documents, catalog.go the permission list. It must not import anything
// from agentctl except package module.
package aws

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/Enforc3rr/agentctl/internal/module"
)

func init() { module.Register(&Module{}) }

// Module implements module.Module for AWS IAM.
type Module struct{}

type account struct {
	Name, ID, AdminRoleARN, Profile string
}

type settings struct {
	Region, Endpoint, Profile, TrustPrincipal, Prefix, Boundary string
	MaxSession                                                  int
	Accounts                                                    []account
}

func parseSettings(c map[string]any) settings {
	s := settings{
		Region:         module.Str(c, "region"),
		Endpoint:       module.Str(c, "endpoint"),
		Profile:        module.Str(c, "profile"),
		TrustPrincipal: module.Str(c, "trust_principal"),
		Prefix:         module.Str(c, "role_prefix"),
		Boundary:       module.Str(c, "permission_boundary_arn"),
		MaxSession:     module.Int(c, "max_session_seconds", 3600),
	}
	if s.Region == "" {
		s.Region = "us-east-1"
	}
	if _, ok := c["role_prefix"]; !ok {
		s.Prefix = "agentctl-"
	}
	for _, m := range module.Maps(c, "accounts") {
		s.Accounts = append(s.Accounts, account{
			Name:         module.Str(m, "name"),
			ID:           module.Str(m, "id"),
			AdminRoleARN: module.Str(m, "admin_role_arn"),
			Profile:      module.Str(m, "profile"),
		})
	}
	return s
}

// resolveAccount finds the account a spec targets. A nil account with nil
// error means "the operator's own account" (no accounts configured).
func (s settings) resolveAccount(ref string) (*account, error) {
	if ref == "" {
		switch len(s.Accounts) {
		case 0:
			return nil, nil
		case 1:
			return &s.Accounts[0], nil
		default:
			return nil, fmt.Errorf("several accounts are configured: set account to one of %s", s.accountNames())
		}
	}
	for i := range s.Accounts {
		if s.Accounts[i].Name == ref || s.Accounts[i].ID == ref {
			return &s.Accounts[i], nil
		}
	}
	if len(s.Accounts) == 0 && ref == legacyConnection {
		return nil, nil // the implicit connection of a config without accounts
	}
	if len(s.Accounts) == 0 && isAccountID(ref) {
		return &account{ID: ref}, nil
	}
	return nil, fmt.Errorf("unknown account %q (configured: %s)", ref, s.accountNames())
}

func (s settings) accountByID(id string) *account {
	for i := range s.Accounts {
		if s.Accounts[i].ID == id {
			return &s.Accounts[i]
		}
	}
	return nil
}

func (s settings) accountNames() string {
	var n []string
	for _, a := range s.Accounts {
		n = append(n, a.Name)
	}
	if len(n) == 0 {
		return "none"
	}
	return strings.Join(n, ", ")
}

func isAccountID(s string) bool {
	if len(s) != 12 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ---------- clients ----------

type clients struct {
	base      sdk.Config
	iam       *iam.Client
	sts       *sts.Client // operator's own credentials
	accountID string
	settings  settings
}

func ctxOf(env *module.Env) context.Context {
	if env != nil && env.Ctx != nil {
		return env.Ctx
	}
	return context.Background()
}

func (s settings) baseConfig(ctx context.Context) (sdk.Config, error) {
	return s.profileConfig(ctx, s.Profile)
}

// profileConfig loads the SDK config for a named shared-config profile (the
// default chain when profile is empty).
func (s settings) profileConfig(ctx context.Context, profile string) (sdk.Config, error) {
	if err := module.CheckEndpoint("modules.aws.endpoint", s.Endpoint); err != nil {
		return sdk.Config{}, err
	}
	opts := []func(*config.LoadOptions) error{config.WithRegion(s.Region)}
	if profile != "" {
		opts = append(opts, config.WithSharedConfigProfile(profile))
	}
	return config.LoadDefaultConfig(ctx, opts...)
}

func (s settings) stsClient(c sdk.Config) *sts.Client {
	return sts.NewFromConfig(c, func(o *sts.Options) {
		if s.Endpoint != "" {
			o.BaseEndpoint = sdk.String(s.Endpoint)
		}
	})
}

func (s settings) iamClient(c sdk.Config) *iam.Client {
	return iam.NewFromConfig(c, func(o *iam.Options) {
		if s.Endpoint != "" {
			o.BaseEndpoint = sdk.String(s.Endpoint)
		}
	})
}

// connect builds clients for the target account. acct nil = operator's account.
func connect(env *module.Env, s settings, acct *account) (*clients, error) {
	ctx := ctxOf(env)
	base, err := s.baseConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("load AWS credentials: %w", err)
	}
	c := &clients{base: base, sts: s.stsClient(base), settings: s}
	mgmt := base
	if acct != nil {
		if err := checkAccountKeys(*acct); err != nil {
			return nil, err
		}
		// A named connection must be the one connected on this machine: a
		// committed change to its profile, sign-in or admin role is refused.
		if err := checkConnectionFingerprint(env, s, acct); err != nil {
			return nil, err
		}
	}
	if acct != nil && acct.Profile != "" {
		// the account is managed with this profile's own credentials, which must
		// reach the account the entry names
		pc, err := s.profileConfig(ctx, acct.Profile)
		if err != nil {
			return nil, fmt.Errorf("load AWS profile %q: %w", acct.Profile, err)
		}
		if err := s.verifyProfileAccount(ctx, pc, acct); err != nil {
			return nil, err
		}
		mgmt = pc
	} else if acct != nil && acct.AdminRoleARN != "" {
		mgmt = base.Copy()
		mgmt.Credentials = sdk.NewCredentialsCache(stscreds.NewAssumeRoleProvider(c.sts, acct.AdminRoleARN, func(o *stscreds.AssumeRoleOptions) {
			o.RoleSessionName = "agentctl-admin"
		}))
	}
	c.iam = s.iamClient(mgmt)
	if acct != nil && acct.ID != "" {
		c.accountID = acct.ID
	} else {
		id, err := s.stsClient(mgmt).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
		if err != nil {
			return nil, fmt.Errorf("sts get-caller-identity: %w", err)
		}
		c.accountID = sdk.ToString(id.Account)
	}
	return c, nil
}

func (c *clients) trustPrincipal(ctx context.Context) (string, error) {
	if c.settings.TrustPrincipal != "" {
		return c.settings.TrustPrincipal, nil
	}
	id, err := c.sts.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return "", fmt.Errorf("find trust principal (set modules.aws.trust_principal): %w", err)
	}
	return "arn:aws:iam::" + sdk.ToString(id.Account) + ":root", nil
}

func notFound(err error) bool {
	var nse *iamtypes.NoSuchEntityException
	return errors.As(err, &nse)
}

// ---------- Info / Validate ----------

func (m *Module) Info() module.Info {
	return module.Info{
		Name:        "aws",
		Description: "AWS IAM: one IAM role per agent per role, in any account of your Organization; STS credentials",
		Config: []module.Field{
			{Name: "region", Type: "string", Description: "AWS region (default us-east-1)"},
			{Name: "profile", Type: "string", Description: "named profile for the operator's credentials (default chain otherwise)"},
			{Name: "endpoint", Type: "string", Description: "custom endpoint for IAM and STS, e.g. LocalStack", Example: "http://localhost:4566"},
			{Name: "accounts", Type: "list", Description: "accounts to manage: {name, id, admin_role_arn or profile}; admin_role_arn is assumed to manage that account, profile (a named profile of ~/.aws/config) is used instead of it with its own credentials", Example: `[{name: prod, id: "111111111111", admin_role_arn: "arn:aws:iam::111111111111:role/OrganizationAccountAccessRole"}, {name: sandbox, id: "444444444444", profile: sandbox}]`},
			{Name: "trust_principal", Type: "string", Description: "ARN allowed to assume agent roles (default: root of the operator's account)"},
			{Name: "role_prefix", Type: "string", Description: "IAM role name prefix (default agentctl-)"},
			{Name: "permission_boundary_arn", Type: "string", Description: "boundary policy attached to every agent role (optional)"},
			{Name: "max_session_seconds", Type: "int", Description: "default credential lifetime (default 3600)"},
		},
		RoleSpec: []module.Field{
			{Name: "account", Type: "string", Description: "account name or id (required when several are configured)", Example: "prod"},
			{Name: "managed_policies", Type: "[]string", Description: "managed policy ARNs to attach", Example: "[arn:aws:iam::aws:policy/AmazonS3ReadOnlyAccess]"},
			{Name: "actions", Type: "[]string", Description: "IAM actions to allow in an inline policy", Example: "[s3:GetObject, s3:ListBucket]"},
			{Name: "resources", Type: "[]string", Description: "resources for actions (default *)", Example: "[arn:aws:s3:::my-bucket, arn:aws:s3:::my-bucket/*]"},
			{Name: "statements", Type: "list", Description: "raw IAM policy statements added to the inline policy"},
			{Name: "session_seconds", Type: "int", Description: "credential lifetime, 900-43200 (default max_session_seconds)"},
		},
	}
}

type roleSpec struct {
	Account    string
	Managed    []string
	Actions    []string
	Resources  []string
	Statements []map[string]any
	Session    int
}

func parseSpec(spec map[string]any, s settings) roleSpec {
	r := roleSpec{
		Account:    module.Str(spec, "account"),
		Managed:    module.StrList(spec, "managed_policies"),
		Actions:    module.StrList(spec, "actions"),
		Resources:  module.StrList(spec, "resources"),
		Statements: module.Maps(spec, "statements"),
		Session:    module.Int(spec, "session_seconds", s.MaxSession),
	}
	sort.Strings(r.Managed)
	return r
}

func (m *Module) ValidateRole(env *module.Env, spec map[string]any) error {
	s := parseSettings(env.Config)
	r := parseSpec(spec, s)
	r.Account = withConnection(env, r.Account)
	if len(r.Managed) == 0 && len(r.Actions) == 0 && len(r.Statements) == 0 {
		return errors.New("set at least one of managed_policies, actions or statements")
	}
	for _, p := range r.Managed {
		if !strings.HasPrefix(p, "arn:") || !strings.Contains(p, ":policy/") {
			return fmt.Errorf("managed policy %q is not a policy ARN", p)
		}
	}
	for _, a := range r.Actions {
		if !actionRe.MatchString(a) {
			return fmt.Errorf("action %q should look like service:Action (wildcards allowed)", a)
		}
	}
	if raw, ok := spec["statements"]; ok && raw != nil && len(r.Statements) != len(anyLen(raw)) {
		return errors.New("statements must be a list of IAM statement objects")
	}
	for i, st := range r.Statements {
		if st["Effect"] == nil || (st["Action"] == nil && st["NotAction"] == nil) {
			return fmt.Errorf("statement %d needs Effect and Action", i+1)
		}
	}
	if r.Session < 900 || r.Session > 43200 {
		return fmt.Errorf("session_seconds %d must be between 900 and 43200", r.Session)
	}
	if _, err := s.resolveAccount(r.Account); err != nil {
		return err
	}
	return nil
}

// withConnection is the account a spec targets: its own account field, else
// the connection the host resolved (the spec is normally pinned already).
func withConnection(env *module.Env, account string) string {
	if account == "" && env != nil {
		return env.Connection
	}
	return account
}

func anyLen(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return []any{v}
}

// ---------- Bind ----------

func (m *Module) Bind(env *module.Env, t module.Target, dryRun bool) ([]module.Change, map[string]string, error) {
	ctx := ctxOf(env)
	s := parseSettings(env.Config)
	r := parseSpec(t.Role.Spec, s)
	r.Account = withConnection(env, r.Account)
	acct, err := s.resolveAccount(r.Account)
	if err != nil {
		return nil, nil, err
	}
	c, err := connect(env, s, acct)
	if err != nil {
		return nil, nil, err
	}
	roleName := t.State["role_name"]
	if roleName == "" {
		roleName = RoleName(s.Prefix, t.Agent.Name, t.Role.Name)
	}
	if t.State["account_id"] != "" && t.State["account_id"] != c.accountID {
		return nil, nil, fmt.Errorf("binding lives in account %s but the role now targets %s: unbind and bind again", t.State["account_id"], c.accountID)
	}
	prevAttached := splitList(t.State["attached"])
	inline := InlinePolicy(r.Actions, r.Resources, r.Statements)
	session := r.Session
	if session < 3600 {
		session = 3600
	}
	var changes []module.Change
	add := func(op, res, detail string) {
		changes = append(changes, module.Change{Op: op, Resource: res, Detail: detail})
	}
	res := "iam role " + roleName + " (account " + c.accountID + ")"

	tags := []iamtypes.Tag{
		{Key: sdk.String("agentctl:agent"), Value: sdk.String(t.Agent.Name)},
		{Key: sdk.String("agentctl:agent-id"), Value: sdk.String(t.Agent.ID)},
		{Key: sdk.String("agentctl:role"), Value: sdk.String(t.Role.Name)},
	}

	got, err := c.iam.GetRole(ctx, &iam.GetRoleInput{RoleName: sdk.String(roleName)})
	exists := err == nil
	if err != nil && !notFound(err) {
		return nil, nil, fmt.Errorf("get role %s: %w", roleName, err)
	}
	if exists && t.State["role_name"] != roleName {
		owner := ""
		for _, tg := range got.Role.Tags {
			if sdk.ToString(tg.Key) == "agentctl:agent-id" {
				owner = sdk.ToString(tg.Value)
			}
		}
		if owner != t.Agent.ID {
			who := owner
			if who == "" {
				who = "none: not created by agentctl"
			}
			return nil, nil, fmt.Errorf("IAM role %s already exists and is not managed by this binding (owned by agent-id %s); use --adopt with its orphan id, or pick another role name", roleName, who)
		}
	}
	var roleARN string
	var current []string // attached managed policies
	if !exists {
		principal, err := c.trustPrincipal(ctx)
		if err != nil {
			return nil, nil, err
		}
		detail := "trusted by " + principal
		if s.Boundary != "" {
			detail += ", boundary " + s.Boundary
		}
		add("create", res, detail)
		roleARN = "arn:aws:iam::" + c.accountID + ":role/" + roleName
		if !dryRun {
			in := &iam.CreateRoleInput{
				RoleName:                 sdk.String(roleName),
				AssumeRolePolicyDocument: sdk.String(TrustPolicy(principal)),
				Description:              sdk.String("agentctl: role " + t.Role.Name + " for agent " + t.Agent.Name),
				MaxSessionDuration:       sdk.Int32(int32(session)),
				Tags:                     tags,
			}
			if s.Boundary != "" {
				in.PermissionsBoundary = sdk.String(s.Boundary)
			}
			out, err := c.iam.CreateRole(ctx, in)
			if err != nil {
				return nil, nil, fmt.Errorf("create role %s: %w", roleName, err)
			}
			roleARN = sdk.ToString(out.Role.Arn)
		}
	} else {
		roleARN = sdk.ToString(got.Role.Arn)
		owner := ""
		ownerID := ""
		for _, tg := range got.Role.Tags {
			switch sdk.ToString(tg.Key) {
			case "agentctl:agent":
				owner = sdk.ToString(tg.Value)
			case "agentctl:agent-id":
				ownerID = sdk.ToString(tg.Value)
			}
		}
		if owner != t.Agent.Name || ownerID != t.Agent.ID {
			add("update", res, "tag agentctl:agent="+t.Agent.Name+" (was "+owner+")")
			if !dryRun {
				if _, err := c.iam.TagRole(ctx, &iam.TagRoleInput{RoleName: sdk.String(roleName), Tags: tags}); err != nil {
					return nil, nil, fmt.Errorf("tag role: %w", err)
				}
			}
		} else {
			add("noop", res, "exists")
		}
		principal, err := c.trustPrincipal(ctx)
		if err != nil {
			return nil, nil, err
		}
		if !SamePolicy(TrustPolicy(principal), sdk.ToString(got.Role.AssumeRolePolicyDocument)) {
			add("update", res, "update trust policy to "+principal)
			if !dryRun {
				if _, err := c.iam.UpdateAssumeRolePolicy(ctx, &iam.UpdateAssumeRolePolicyInput{RoleName: sdk.String(roleName), PolicyDocument: sdk.String(TrustPolicy(principal))}); err != nil {
					return nil, nil, fmt.Errorf("update trust policy: %w", err)
				}
			}
		}
		if s.Boundary != "" && (got.Role.PermissionsBoundary == nil || sdk.ToString(got.Role.PermissionsBoundary.PermissionsBoundaryArn) != s.Boundary) {
			add("update", res, "permission boundary "+s.Boundary)
			if !dryRun {
				if _, err := c.iam.PutRolePermissionsBoundary(ctx, &iam.PutRolePermissionsBoundaryInput{RoleName: sdk.String(roleName), PermissionsBoundary: sdk.String(s.Boundary)}); err != nil {
					return nil, nil, fmt.Errorf("set boundary: %w", err)
				}
			}
		}
		if got.Role.MaxSessionDuration != nil && int(*got.Role.MaxSessionDuration) < r.Session {
			add("update", res, fmt.Sprintf("max session %ds", session))
			if !dryRun {
				if _, err := c.iam.UpdateRole(ctx, &iam.UpdateRoleInput{RoleName: sdk.String(roleName), MaxSessionDuration: sdk.Int32(int32(session))}); err != nil {
					return nil, nil, fmt.Errorf("update role: %w", err)
				}
			}
		}
		current, err = attachedPolicies(ctx, c.iam, roleName)
		if err != nil {
			return nil, nil, err
		}
	}

	for _, p := range r.Managed {
		if contains(current, p) {
			continue
		}
		add("attach", "policy "+p, "to "+roleName)
		if !dryRun {
			if _, err := c.iam.AttachRolePolicy(ctx, &iam.AttachRolePolicyInput{RoleName: sdk.String(roleName), PolicyArn: sdk.String(p)}); err != nil {
				return nil, nil, fmt.Errorf("attach %s: %w", p, err)
			}
		}
	}
	for _, p := range prevAttached {
		if contains(r.Managed, p) || !contains(current, p) {
			continue
		}
		add("detach", "policy "+p, "from "+roleName)
		if !dryRun {
			if _, err := c.iam.DetachRolePolicy(ctx, &iam.DetachRolePolicyInput{RoleName: sdk.String(roleName), PolicyArn: sdk.String(p)}); err != nil && !notFound(err) {
				return nil, nil, fmt.Errorf("detach %s: %w", p, err)
			}
		}
	}

	// Inline policy.
	var curInline string
	if exists {
		out, err := c.iam.GetRolePolicy(ctx, &iam.GetRolePolicyInput{RoleName: sdk.String(roleName), PolicyName: sdk.String(InlinePolicyName)})
		if err == nil {
			curInline = sdk.ToString(out.PolicyDocument)
		} else if !notFound(err) {
			return nil, nil, fmt.Errorf("get inline policy: %w", err)
		}
	}
	ires := "inline policy " + InlinePolicyName + " on " + roleName
	switch {
	case inline == "" && curInline != "":
		add("delete", ires, "")
		if !dryRun {
			if _, err := c.iam.DeleteRolePolicy(ctx, &iam.DeleteRolePolicyInput{RoleName: sdk.String(roleName), PolicyName: sdk.String(InlinePolicyName)}); err != nil && !notFound(err) {
				return nil, nil, fmt.Errorf("delete inline policy: %w", err)
			}
		}
	case inline != "" && (curInline == "" || !SamePolicy(inline, curInline)):
		op := "create"
		if curInline != "" {
			op = "update"
		}
		add(op, ires, strings.Join(DescribePolicy(inline), "; "))
		if !dryRun {
			if _, err := c.iam.PutRolePolicy(ctx, &iam.PutRolePolicyInput{RoleName: sdk.String(roleName), PolicyName: sdk.String(InlinePolicyName), PolicyDocument: sdk.String(inline)}); err != nil {
				return nil, nil, fmt.Errorf("put inline policy: %w", err)
			}
		}
	}

	state := map[string]string{
		"account_id": c.accountID,
		"role_name":  roleName,
		"role_arn":   roleARN,
		"attached":   strings.Join(r.Managed, ","),
	}
	return changes, state, nil
}

func attachedPolicies(ctx context.Context, c *iam.Client, roleName string) ([]string, error) {
	var out []string
	p := iam.NewListAttachedRolePoliciesPaginator(c, &iam.ListAttachedRolePoliciesInput{RoleName: sdk.String(roleName)})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			if notFound(err) {
				return out, nil
			}
			return nil, fmt.Errorf("list attached policies: %w", err)
		}
		for _, ap := range page.AttachedPolicies {
			out = append(out, sdk.ToString(ap.PolicyArn))
		}
	}
	sort.Strings(out)
	return out, nil
}

func inlinePolicyNames(ctx context.Context, c *iam.Client, roleName string) ([]string, error) {
	var out []string
	p := iam.NewListRolePoliciesPaginator(c, &iam.ListRolePoliciesInput{RoleName: sdk.String(roleName)})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			if notFound(err) {
				return out, nil
			}
			return nil, fmt.Errorf("list inline policies: %w", err)
		}
		out = append(out, page.PolicyNames...)
	}
	return out, nil
}

// connectForState connects to the account a binding lives in.
func connectForState(env *module.Env, t module.Target) (*clients, settings, error) {
	s := parseSettings(env.Config)
	var acct *account
	if id := t.State["account_id"]; id != "" {
		acct = s.accountByID(id)
		if acct == nil && len(s.Accounts) > 0 {
			return nil, s, fmt.Errorf("account %s is no longer in modules.aws.accounts", id)
		}
	} else {
		var err error
		if acct, err = s.resolveAccount(withConnection(env, module.Str(t.Role.Spec, "account"))); err != nil {
			return nil, s, err
		}
	}
	c, err := connect(env, s, acct)
	return c, s, err
}

// ---------- Unbind ----------

func (m *Module) Unbind(env *module.Env, t module.Target, dryRun bool) ([]module.Change, error) {
	roleName := t.State["role_name"]
	if roleName == "" {
		return nil, nil
	}
	ctx := ctxOf(env)
	c, _, err := connectForState(env, t)
	if err != nil {
		return nil, err
	}
	var changes []module.Change
	add := func(op, res, detail string) {
		changes = append(changes, module.Change{Op: op, Resource: res, Detail: detail})
	}
	if _, err := c.iam.GetRole(ctx, &iam.GetRoleInput{RoleName: sdk.String(roleName)}); err != nil {
		if notFound(err) {
			add("noop", "iam role "+roleName, "already gone")
			return changes, nil
		}
		return nil, fmt.Errorf("get role %s: %w", roleName, err)
	}
	attached, err := attachedPolicies(ctx, c.iam, roleName)
	if err != nil {
		return nil, err
	}
	for _, p := range attached {
		add("detach", "policy "+p, "from "+roleName)
		if !dryRun {
			if _, err := c.iam.DetachRolePolicy(ctx, &iam.DetachRolePolicyInput{RoleName: sdk.String(roleName), PolicyArn: sdk.String(p)}); err != nil && !notFound(err) {
				return nil, fmt.Errorf("detach %s: %w", p, err)
			}
		}
	}
	inl, err := inlinePolicyNames(ctx, c.iam, roleName)
	if err != nil {
		return nil, err
	}
	for _, n := range inl {
		add("delete", "inline policy "+n+" on "+roleName, "")
		if !dryRun {
			if _, err := c.iam.DeleteRolePolicy(ctx, &iam.DeleteRolePolicyInput{RoleName: sdk.String(roleName), PolicyName: sdk.String(n)}); err != nil && !notFound(err) {
				return nil, fmt.Errorf("delete inline policy %s: %w", n, err)
			}
		}
	}
	add("delete", "iam role "+roleName+" (account "+c.accountID+")", "")
	if !dryRun {
		if _, err := c.iam.DeleteRole(ctx, &iam.DeleteRoleInput{RoleName: sdk.String(roleName)}); err != nil && !notFound(err) {
			return nil, fmt.Errorf("delete role %s: %w", roleName, err)
		}
	}
	return changes, nil
}

// ---------- Credentials ----------

func (m *Module) Credentials(env *module.Env, t module.Target) (*module.Credentials, error) {
	roleARN := t.State["role_arn"]
	if roleARN == "" {
		return nil, errors.New("binding has no role_arn: run `agentctl bind` again")
	}
	ctx := ctxOf(env)
	s := parseSettings(env.Config)
	r := parseSpec(t.Role.Spec, s)
	base, err := s.baseConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("load AWS credentials: %w", err)
	}
	out, err := s.stsClient(base).AssumeRole(ctx, &sts.AssumeRoleInput{
		RoleArn:         sdk.String(roleARN),
		RoleSessionName: sdk.String(module.ShortName(64, "agentctl", t.Agent.Name)),
		DurationSeconds: sdk.Int32(int32(r.Session)),
	})
	if err != nil {
		return nil, fmt.Errorf("assume %s: %w", roleARN, err)
	}
	cr := out.Credentials
	var exp *time.Time
	if cr.Expiration != nil {
		e := cr.Expiration.UTC()
		exp = &e
	}
	profile := t.Role.Name
	file := fmt.Sprintf("[%s]\naws_access_key_id = %s\naws_secret_access_key = %s\naws_session_token = %s\nregion = %s\n",
		profile, sdk.ToString(cr.AccessKeyId), sdk.ToString(cr.SecretAccessKey), sdk.ToString(cr.SessionToken), s.Region)
	envv := map[string]string{
		// Agents read the shared credentials file so `agentctl refresh` can rotate keys
		// under a running agent. Static key env vars would win over the file and go stale.
		"AWS_SHARED_CREDENTIALS_FILE": "${AGENTCTL_CREDENTIALS_DIR}/aws-credentials",
		"AWS_PROFILE":                 profile,
		"AWS_REGION":                  s.Region,
		"AWS_DEFAULT_REGION":          s.Region,
		// Blank out the operator's own keys, which `agentctl run` and
		// `eval $(agentctl creds)` would otherwise inherit and which beat the profile.
		"AWS_ACCESS_KEY_ID":     "",
		"AWS_SECRET_ACCESS_KEY": "",
		"AWS_SESSION_TOKEN":     "",
		"AWS_SECURITY_TOKEN":    "",
	}
	if s.Endpoint != "" {
		envv["AWS_ENDPOINT_URL"] = s.Endpoint
	}
	return &module.Credentials{Env: envv, Files: map[string]string{"aws-credentials": file}, Expires: exp}, nil
}

// ---------- Effective ----------

func (m *Module) Effective(env *module.Env, t module.Target) ([]string, error) {
	s := parseSettings(env.Config)
	r := parseSpec(t.Role.Spec, s)
	roleName := t.State["role_name"]
	head := []string{"role " + t.State["role_arn"]}
	fromSpec := func(reason string) []string {
		out := append(head, "(from spec: "+reason+")")
		for _, p := range r.Managed {
			out = append(out, "policy "+p)
		}
		if doc := InlinePolicy(r.Actions, r.Resources, r.Statements); doc != "" {
			out = append(out, DescribePolicy(doc)...)
		}
		return out
	}
	if roleName == "" {
		return fromSpec("not bound yet"), nil
	}
	ctx := ctxOf(env)
	c, _, err := connectForState(env, t)
	if err != nil {
		return fromSpec(err.Error()), nil
	}
	if _, err := c.iam.GetRole(ctx, &iam.GetRoleInput{RoleName: sdk.String(roleName)}); err != nil {
		if notFound(err) {
			return append(head, "! role is missing in AWS: run `agentctl bind` again"), nil
		}
		return fromSpec(err.Error()), nil
	}
	out := head
	if s.Boundary != "" {
		out = append(out, "boundary "+s.Boundary)
	}
	attached, err := attachedPolicies(ctx, c.iam, roleName)
	if err != nil {
		return fromSpec(err.Error()), nil
	}
	for _, p := range attached {
		out = append(out, "policy "+p)
	}
	names, err := inlinePolicyNames(ctx, c.iam, roleName)
	if err != nil {
		return fromSpec(err.Error()), nil
	}
	for _, n := range names {
		pol, err := c.iam.GetRolePolicy(ctx, &iam.GetRolePolicyInput{RoleName: sdk.String(roleName), PolicyName: sdk.String(n)})
		if err != nil {
			continue
		}
		out = append(out, DescribePolicy(sdk.ToString(pol.PolicyDocument))...)
	}
	return out, nil
}

// RolePermissions lists the actions and AWS-managed policy ARNs in a spec.
// Customer-managed policies are not checked: the catalogue only lists those
// of the first configured account.
func (m *Module) RolePermissions(spec map[string]any) []string {
	out := module.StrList(spec, "actions")
	for _, p := range module.StrList(spec, "managed_policies") {
		if strings.HasPrefix(p, "arn:aws:iam::aws:policy/") {
			out = append(out, p)
		}
	}
	return out
}

// Check calls STS GetCallerIdentity with the operator's credentials
// (module.Checker).
func (m *Module) Check(env *module.Env) (string, error) {
	s := parseSettings(env.Config)
	for _, a := range s.Accounts {
		if err := checkAccountKeys(a); err != nil {
			return "", err
		}
		if err := checkConnectionFingerprint(env, s, &a); err != nil {
			return "", err
		}
	}
	base, err := s.baseConfig(ctxOf(env))
	if err != nil {
		return "", fmt.Errorf("load AWS credentials: %w", err)
	}
	id, err := s.stsClient(base).GetCallerIdentity(ctxOf(env), &sts.GetCallerIdentityInput{})
	if err != nil {
		return "", fmt.Errorf("sts get-caller-identity: %w", err)
	}
	return fmt.Sprintf("account %s, %s", sdk.ToString(id.Account), sdk.ToString(id.Arn)), nil
}

// checkAccountKeys refuses an accounts entry that names both a profile and an
// admin_role_arn: which credentials manage the account would be a silent
// choice. (Using the profile as the base for assuming admin_role_arn is a
// follow-up, see docs/plans/0034-role-builder.md.)
func checkAccountKeys(a account) error {
	if a.Profile != "" && a.AdminRoleARN != "" {
		return fmt.Errorf("modules.aws.accounts: %s sets both profile and admin_role_arn: use one of them", accountLabel(a))
	}
	return nil
}

func accountLabel(a account) string {
	if a.Name != "" {
		return a.Name
	}
	return a.ID
}

// profileVerifyTTL is how long a successful account check is trusted: a profile
// re-pointed meanwhile is caught at the next check after it. profileClock is
// replaced by tests.
const profileVerifyTTL = 5 * time.Minute

var (
	profileClock    = time.Now
	profileVerified sync.Map // key (endpoint, profile, id) -> time of the successful check
)

// verifyProfileAccount asks STS which account the profile's credentials belong
// to and refuses when it is not the id of the accounts entry: otherwise a
// wrong or re-pointed profile would create IAM roles in another account while
// the config, trust ARNs and audit log name the configured one.
func (s settings) verifyProfileAccount(ctx context.Context, pc sdk.Config, a *account) error {
	if a.ID == "" {
		return nil
	}
	key := s.Endpoint + "|" + a.Profile + "|" + a.ID
	if at, ok := profileVerified.Load(key); ok && profileClock().Sub(at.(time.Time)) < profileVerifyTTL {
		return nil
	}
	id, err := s.stsClient(pc).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return fmt.Errorf("profile %s: sts get-caller-identity: %w", a.Profile, err)
	}
	if got := sdk.ToString(id.Account); got != a.ID {
		return fmt.Errorf("profile %s reaches account %s, but modules.aws.accounts says %s; fix the profile or the id", a.Profile, got, a.ID)
	}
	profileVerified.Store(key, profileClock())
	return nil
}
