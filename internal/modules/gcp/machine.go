package gcp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// What this machine says about itself when it is a Google VM (plan 0049).
// The metadata server is asked only at its two fixed addresses, with the
// Metadata-Flavor header sent and checked in the answer, with a short
// timeout, no proxy and no redirects, and only when the machine looks like a
// Google VM. Never in tests. The agent itself never reaches it: see
// CLOUDSDK_CORE_CHECK_GCE_METADATA in commands.go.

var metadataBases = []string{"http://metadata.google.internal/computeMetadata/v1", "http://169.254.169.254/computeMetadata/v1"}

// looksLikeGoogleVM reads the DMI product name. Tests replace it.
var looksLikeGoogleVM = func() bool {
	if testing.Testing() {
		return false
	}
	for _, f := range []string{"/sys/class/dmi/id/product_name", "/sys/class/dmi/id/sys_vendor"} {
		if b, err := os.ReadFile(f); err == nil && strings.Contains(string(b), "Google") {
			return true
		}
	}
	return false
}

// metadataGet fetches one path from the metadata server. Tests replace it.
var metadataGet = func(ctx context.Context, path string) (string, error) {
	var last error
	for _, base := range metadataBases {
		v, err := metadataFetch(ctx, base, path)
		if err == nil {
			return v, nil
		}
		last = err
	}
	return "", last
}

// metadataFetch asks one metadata address. The answer counts only when it
// carries Metadata-Flavor: Google as well.
func metadataFetch(ctx context.Context, base, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", base+path, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Metadata-Flavor", "Google")
	c := &http.Client{Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", errors.New("metadata server answered " + resp.Status)
	}
	if resp.Header.Get("Metadata-Flavor") != "Google" {
		return "", errors.New("the answer is not from the Google metadata server")
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return strings.TrimSpace(string(b)), err
}

// vmIdentity is the VM's own project and service account.
type vmIdentity struct {
	Project, Account string
	Scopes           []string
}

var (
	vmMu    sync.Mutex
	vmAt    time.Time
	vmCache *vmIdentity
)

// vmInfo returns the identity of this Google VM, or nil when this is not
// one. The answer is kept for five minutes.
func vmInfo(ctx context.Context, fresh ...bool) *vmIdentity {
	if !looksLikeGoogleVM() {
		return nil
	}
	vmMu.Lock()
	defer vmMu.Unlock()
	if !vmAt.IsZero() && time.Since(vmAt) < 5*time.Minute && !(len(fresh) > 0 && fresh[0]) {
		return vmCache
	}
	vmAt, vmCache = time.Now(), nil
	proj, err := metadataGet(ctx, "/project/project-id")
	if err != nil || proj == "" {
		return nil
	}
	acct, err := metadataGet(ctx, "/instance/service-accounts/default/email")
	if err != nil || acct == "" {
		return nil
	}
	sc, _ := metadataGet(ctx, "/instance/service-accounts/default/scopes")
	vmCache = &vmIdentity{Project: proj, Account: acct, Scopes: strings.Fields(sc)}
	return vmCache
}

// canManageIAM: only the cloud-platform scope lets a token manage IAM.
func (v *vmIdentity) canManageIAM() bool {
	for _, s := range v.Scopes {
		if s == "https://www.googleapis.com/auth/cloud-platform" {
			return true
		}
	}
	return false
}

// vmScopeWarning is the short form, shown next to the account.
const vmScopeWarning = "default access scopes: cannot create roles. Change the VM's scopes to full access (cloud-platform), or use a gcloud account (gcloud auth login)"

const scopeProblem = "This server's own access scopes are the default set, which cannot manage IAM, so it cannot create service accounts or roles. Stop the VM, change its access scopes to \"Allow full access to all Cloud APIs\" (cloud-platform), and start it again. Or connect a gcloud account instead."
