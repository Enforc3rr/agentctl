package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// setExpiry rewrites a binding's expiry directly, to simulate time passing.
func setExpiry(t *testing.T, a *App, agent, role string, at time.Time) {
	t.Helper()
	err := a.WS.Update(func(st *model.State) error {
		ag, _ := st.Agent(agent)
		r, _ := st.Role(role)
		st.Binding(ag.ID, r.ID).ExpiresAt = &at
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func expiryFixture(t *testing.T) *App {
	t.Helper()
	a := newApp(t)
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "xa", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{"xr-old", "xr-live", "xr-forever"} {
		if _, err := a.CreateRole(r, "fake", "", map[string]any{"perms": "read"}); err != nil {
			t.Fatal(err)
		}
	}
	soon := time.Now().Add(time.Hour)
	if _, err := a.BindExpiring("xa", "xr-old", "", &soon); err != nil {
		t.Fatal(err)
	}
	if _, err := a.BindExpiring("xa", "xr-live", "", &soon); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Bind("xa", "xr-forever", ""); err != nil {
		t.Fatal(err)
	}
	setExpiry(t, a, "xa", "xr-old", time.Now().Add(-time.Minute))
	return a
}

func TestIssueCredentialsSkipsExpired(t *testing.T) {
	a := expiryFixture(t)
	_, is, err := a.IssueCredentials("xa", "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range is.Warnings {
		found = found || strings.Contains(w, "fake/xr-old expired")
	}
	if !found {
		t.Fatalf("no expiry warning: %v", is.Warnings)
	}
	// The two live bindings still issue (they collide on the same env var).
	if is.Env["FAKE_TOKEN"] == "" || strings.Contains(is.Env["FAKE_TOKEN"], "xr-old") {
		t.Fatalf("token = %q", is.Env["FAKE_TOKEN"])
	}
}

func TestEffectiveShowsExpiry(t *testing.T) {
	a := expiryFixture(t)
	perms, err := a.Effective("xa", "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, p := range perms {
		got[p.Role] = p.Expiry
	}
	if got["xr-old"] != "EXPIRED" || !strings.HasPrefix(got["xr-live"], "expires in ") || got["xr-forever"] != "" {
		t.Fatalf("expiry = %v", got)
	}
}

func TestExpireRemovesOnlyExpired(t *testing.T) {
	a := expiryFixture(t)
	items, err := a.ListExpired()
	if err != nil || len(items) != 1 || items[0].Role != "xr-old" {
		t.Fatalf("expired = %+v, %v", items, err)
	}
	// Listing changes nothing (what --dry-run does).
	if !fake.exists("res-xa-xr-old") {
		t.Fatal("listing removed the resource")
	}
	for _, it := range a.Expire(items) {
		if it.Error != "" {
			t.Fatal(it.Error)
		}
	}
	if fake.exists("res-xa-xr-old") {
		t.Fatal("expired resource not deleted")
	}
	if !fake.exists("res-xa-xr-live") || !fake.exists("res-xa-xr-forever") {
		t.Fatal("unexpired resources were removed")
	}
	st, _ := a.Load()
	if len(st.Bindings) != 2 {
		t.Fatalf("bindings = %d", len(st.Bindings))
	}
	last := st.Audit[len(st.Audit)-1]
	if last.Action != "unbind.expired" || !strings.Contains(last.Detail, "expired") {
		t.Fatalf("audit = %+v", last)
	}
	if again, _ := a.ListExpired(); len(again) != 0 {
		t.Fatalf("still expired: %+v", again)
	}
}

func TestRebindRenewsExpiry(t *testing.T) {
	a := expiryFixture(t)
	later := time.Now().Add(48 * time.Hour).Truncate(time.Second)
	if _, err := a.BindExpiring("xa", "xr-old", "", &later); err != nil {
		t.Fatal(err)
	}
	// Binding again without an expiry leaves it alone.
	if _, err := a.Bind("xa", "xr-old", ""); err != nil {
		t.Fatal(err)
	}
	st, _ := a.Load()
	ag, _ := st.Agent("xa")
	r, _ := st.Role("xr-old")
	if b := st.Binding(ag.ID, r.ID); b.ExpiresAt == nil || !b.ExpiresAt.Equal(later) || b.Expired(time.Now()) {
		t.Fatalf("expiry = %v", b.ExpiresAt)
	}
}

func TestExpireMatchesBindingID(t *testing.T) {
	a := expiryFixture(t)
	items, err := a.ListExpired()
	if err != nil || len(items) != 1 || items[0].BindingID == "" {
		t.Fatalf("expired = %+v, %v", items, err)
	}
	// Simulate the agent being deleted and re-created with the same name and
	// an (also expired) binding to the same role since the listing.
	err = a.WS.Update(func(st *model.State) error {
		ag, _ := st.Agent("xa")
		r, _ := st.Role("xr-old")
		st.Binding(ag.ID, r.ID).ID = model.NewID("bi")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range a.Expire(items) {
		if it.Error != "" {
			t.Fatal(it.Error)
		}
	}
	if !fake.exists("res-xa-xr-old") {
		t.Fatal("expire removed a binding it did not list")
	}
}

func TestExpireWithoutBindingIDFails(t *testing.T) {
	a := expiryFixture(t)
	out := a.Expire([]ExpiredBinding{{Agent: "xa", Role: "xr-old"}})
	if out[0].Error == "" {
		t.Fatal("expire without a binding id reported success")
	}
	if !fake.exists("res-xa-xr-old") {
		t.Fatal("removed without a binding id")
	}
}

func TestUpdateRoleUnchangedSpecSkipsValidation(t *testing.T) {
	a := newApp(t)
	if _, err := a.CreateRole("ur", "fake", "", map[string]any{"perms": "read"}); err != nil {
		t.Fatal(err)
	}
	// Make the stored spec one the module would now reject (as a newer
	// check would), then change only the description.
	err := a.WS.Update(func(st *model.State) error {
		r, _ := st.Role("ur")
		r.Spec = map[string]any{}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.UpdateRole("ur", "new description", map[string]any{}); err != nil {
		t.Fatalf("description-only update: %v", err)
	}
	if err := a.UpdateRole("ur", "", map[string]any{"other": 1}); err == nil {
		t.Fatal("a changed invalid spec was accepted")
	}
}

func TestExpireClearsStaleCredentialsOncePerAgent(t *testing.T) {
	a := expiryFixture(t)
	setExpiry(t, a, "xa", "xr-live", time.Now().Add(-time.Second))
	ag, is, _ := a.IssueCredentials("xa", "")
	dir, err := a.WriteCredentials(ag, is)
	if err != nil {
		t.Fatal(err)
	}
	items, err := a.ListExpired()
	if err != nil || len(items) != 2 {
		t.Fatalf("%v %v", items, err)
	}
	calls := fake.credCalls
	for _, it := range a.Expire(items) {
		if it.Error != "" {
			t.Fatal(it.Error)
		}
	}
	if fake.credCalls != calls {
		t.Fatal("stopped agent cleanup made credential calls")
	}
	if _, err := os.Stat(filepath.Join(dir, "fake")); !os.IsNotExist(err) {
		t.Fatalf("expired roles' files still on disk: %v", err)
	}
}
