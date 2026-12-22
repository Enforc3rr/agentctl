package gcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/module"
)

func fakeVM(t *testing.T, scopes string) {
	t.Helper()
	vmMu.Lock()
	vmAt, vmCache = vmAt.AddDate(-1, 0, 0), nil
	vmMu.Unlock()
	t.Cleanup(func() { vmMu.Lock(); vmAt, vmCache = vmAt.AddDate(-1, 0, 0), nil; vmMu.Unlock() })
	oldL, oldG := looksLikeGoogleVM, metadataGet
	looksLikeGoogleVM = func() bool { return true }
	metadataGet = func(_ context.Context, p string) (string, error) {
		switch p {
		case "/project/project-id":
			return "vm-proj", nil
		case "/instance/service-accounts/default/email":
			return "sa@vm-proj.iam.gserviceaccount.com", nil
		case "/instance/service-accounts/default/scopes":
			return scopes, nil
		}
		return "", errors.New("no")
	}
	t.Cleanup(func() { looksLikeGoogleVM, metadataGet = oldL, oldG })
}

func TestDiscoverNamesProjectAccountAndSelected(t *testing.T) {
	_, env, _ := gcloudFixture(t)
	if err := os.WriteFile(filepath.Join(os.Getenv("CLOUDSDK_CONFIG"), "active_config"), []byte("prod\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	step, err := (&GCP{}).Discover(env)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]module.ConnectCandidate{}
	for _, c := range step.Candidates {
		by[c.ID] = c
	}
	p := by["prod"]
	if p.Target != "proj-prod" || p.Identity != "me@acme.test" || !p.Selected || p.Name != "proj-prod" || !strings.Contains(p.Source, "configuration prod") {
		t.Fatalf("prod %+v", p)
	}
	e := by["empty"]
	if e.Ask == nil || e.Ask.Field != "project" || e.Base["configuration"] != "empty" || len(e.Ask.Suggestions) != 2 {
		t.Fatalf("a configuration without a project must ask: %+v", e)
	}
	if _, ok := by["vm"]; ok {
		t.Fatal("no VM candidate off a Google VM (and never in tests)")
	}
}

func TestConnectAskedProject(t *testing.T) {
	f, env, _ := gcloudFixture(t)
	f.Projects = map[string]bool{"proj-x": true}
	manual := map[string]any{"name": "proj-x", "project": "proj-x", "configuration": "empty"}
	if _, err := (&GCP{}).Connect(env, nil, manual, nil); err == nil || !strings.Contains(err.Error(), "consent") {
		t.Fatalf("needs consent: %v", err)
	}
	patch, err := (&GCP{}).Connect(env, nil, manual, []string{"empty"})
	if err != nil || len(patch.Add) != 1 || module.Str(patch.Add[0], "configuration") != "empty" {
		t.Fatalf("%v %+v", err, patch)
	}
}

func TestVMCandidateAndScopes(t *testing.T) {
	fakeVM(t, "https://www.googleapis.com/auth/devstorage.read_only https://www.googleapis.com/auth/logging.write")
	_, env, _ := gcloudFixture(t)
	step, _ := (&GCP{}).Discover(env)
	var vm *module.ConnectCandidate
	for i, c := range step.Candidates {
		if c.ID == "vm" {
			vm = &step.Candidates[i]
		}
	}
	if vm == nil || vm.Target != "vm-proj" || vm.Identity != "sa@vm-proj.iam.gserviceaccount.com" || vm.Consent {
		t.Fatalf("vm %+v", vm)
	}
	_, err := (&GCP{}).Connect(env, map[string]string{"vm": "vm-proj"}, nil, nil)
	var fe *module.FriendlyError
	if !errors.As(err, &fe) || !strings.Contains(err.Error(), "cannot manage IAM") {
		t.Fatalf("default scopes must give the plain message: %v", err)
	}
}

func TestMetadataFlavorCheckedBothWays(t *testing.T) {
	var sent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = r.Header.Get("Metadata-Flavor")
		if r.URL.Path == "/good" {
			w.Header().Set("Metadata-Flavor", "Google")
		}
		w.Write([]byte("x\n"))
	}))
	defer srv.Close()
	if v, err := metadataFetch(context.Background(), srv.URL, "/good"); err != nil || v != "x" || sent != "Google" {
		t.Fatalf("%q %v %q", v, err, sent)
	}
	if _, err := metadataFetch(context.Background(), srv.URL, "/bad"); err == nil {
		t.Fatal("an answer without the flavor header must be refused")
	}
}

func TestExpiredSignInIsAFixableError(t *testing.T) {
	_, env, _ := gcloudFixture(t)
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "gcloud"), []byte("#!/bin/sh\necho 'Reauthentication failed. Please run gcloud auth login' >&2\nexit 1\n"), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := (&GCP{}).Connect(env, map[string]string{"prod": "prod"}, nil, []string{"prod"})
	var fx *module.FixError
	if !errors.As(err, &fx) || !strings.HasPrefix(strings.Join(fx.Command, " "), "gcloud auth login") || strings.Contains(err.Error(), "Reauth") {
		t.Fatalf("%v", err)
	}
}
