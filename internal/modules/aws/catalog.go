package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// PolicyJSURL is AWS's policy generator data: every service and IAM action.
var PolicyJSURL = "https://awspolicygen.s3.amazonaws.com/js/policies.js"

const actionsCacheTTL = 7 * 24 * time.Hour

func (m *Module) Catalog(env *module.Env, query string) ([]module.Permission, error) {
	ctx := ctxOf(env)
	s := parseSettings(env.Config)
	var all []module.Permission
	var errs []error

	if pols, err := managedPolicies(env, s); err == nil {
		all = append(all, pols...)
	} else {
		errs = append(errs, err)
		fmt.Fprintf(os.Stderr, "warning: managed policies unavailable (AWS credentials?): %v\n", err)
	}
	if acts, err := iamActions(ctx, env.CacheDir); err == nil {
		all = append(all, acts...)
	} else {
		errs = append(errs, err)
		fmt.Fprintf(os.Stderr, "warning: IAM action list unavailable, showing managed policies only: %v\n", err)
	}
	if len(all) == 0 && len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return rank(module.Filter(all, query), query), nil
}

// rank puts exact service matches first: "s3 get" lists s3:Get* before s3-object-lambda:Get*.
func rank(perms []module.Permission, query string) []module.Permission {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return perms
	}
	prefix := words[0] + ":"
	sort.SliceStable(perms, func(i, j int) bool {
		a := strings.HasPrefix(strings.ToLower(perms[i].ID), prefix)
		b := strings.HasPrefix(strings.ToLower(perms[j].ID), prefix)
		return a && !b
	})
	return perms
}

func managedPolicies(env *module.Env, s settings) ([]module.Permission, error) {
	ctx := ctxOf(env)
	var acct *account
	if len(s.Accounts) > 0 {
		acct = &s.Accounts[0]
	}
	c, err := connect(env, s, acct)
	if err != nil {
		return nil, err
	}
	var out []module.Permission
	p := iam.NewListPoliciesPaginator(c.iam, &iam.ListPoliciesInput{Scope: iamtypes.PolicyScopeTypeAll})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list managed policies: %w", err)
		}
		for _, pol := range page.Policies {
			out = append(out, module.Permission{
				ID:          sdk.ToString(pol.Arn),
				Kind:        "policy",
				Title:       sdk.ToString(pol.PolicyName),
				Description: sdk.ToString(pol.Description),
			})
		}
	}
	return out, nil
}

// iamActions returns every IAM action, from a 7-day cache or policies.js.
func iamActions(ctx context.Context, cacheDir string) ([]module.Permission, error) {
	var cachePath string
	if cacheDir != "" {
		cachePath = filepath.Join(cacheDir, "actions.json")
		if st, err := os.Stat(cachePath); err == nil && time.Since(st.ModTime()) < actionsCacheTTL {
			if perms, err := readCache(cachePath); err == nil {
				return perms, nil
			}
		}
	}
	fmt.Fprintln(os.Stderr, "Downloading the IAM action list from AWS (cached for 7 days)...")
	perms, fetchErr := fetchActions(ctx)
	if fetchErr == nil {
		if cachePath != "" {
			if b, err := json.Marshal(perms); err == nil {
				_ = os.WriteFile(cachePath, b, 0o600)
			}
		}
		return perms, nil
	}
	// Offline: a stale cache beats nothing.
	if cachePath != "" {
		if perms, err := readCache(cachePath); err == nil {
			return perms, nil
		}
	}
	return nil, fetchErr
}

func readCache(p string) ([]module.Permission, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var perms []module.Permission
	if err := json.Unmarshal(b, &perms); err != nil || len(perms) == 0 {
		return nil, errors.New("bad cache")
	}
	return perms, nil
}

func fetchActions(ctx context.Context) ([]module.Permission, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, PolicyJSURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch IAM action list: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch IAM action list: HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	return ParsePolicyJS(b)
}
