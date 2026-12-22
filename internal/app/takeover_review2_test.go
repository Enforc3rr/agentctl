package app

import (
	"context"
	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

func boundTo(a *App, agent, role string) *model.Binding {
	st, _ := a.Load()
	r, err := st.Role(role)
	if err != nil {
		return nil
	}
	return st.Binding(st.AgentByIDName(agent), r.ID)
}

// A take-over fails halfway (the old agent was started again), then retries.
// Retry roles come only from the record in the state.
func TestRetryRolesComeFromTheRecordOnly(t *testing.T) {
	a, old := takeFix(t)
	ctx := context.Background()
	if _, err := a.CreateRole("admin", "fake", "", map[string]any{"perms": "admin"}); err != nil {
		t.Fatal(err)
	}
	p, err := a.TakeOver(ctx, "vm-monitor", TakeOverOpts{})
	if err != nil || len(p.Errors) > 0 {
		t.Fatalf("%v %v", err, p.Errors)
	}
	takeOverHook = func() { a.StartAgent("vm-monitor") }
	_, err = a.TakeOverExecute(ctx, p, nil)
	takeOverHook = nil
	if err == nil {
		t.Fatal("first try must fail halfway")
	}
	a.StopAgent("vm-monitor")
	st, _ := a.Load()
	rec := st.TakeOverOf(old.ID)
	if rec == nil || len(rec.Roles) != 1 || rec.Roles[0].Name != "vm-read" {
		t.Fatalf("record kept with the first plan's roles: %+v", rec)
	}
	// a role bound to the old agent in between: listed as not given
	if _, err := a.Bind("vm-monitor", "admin", ""); err != nil {
		t.Fatal(err)
	}
	p2, err := a.TakeOver(ctx, "vm-monitor", TakeOverOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if !p2.Resume || p2.New != p.New {
		t.Fatalf("retry carries on with %s: %+v", p.New, p2.Resume)
	}
	for _, r := range p2.roles {
		if r.Name == "admin" {
			t.Fatal("a role bound in between is in the plan")
		}
	}
	if !strings.Contains(strings.Join(p2.Warnings, "|"), "admin") {
		t.Fatalf("not given must be listed: %v", p2.Warnings)
	}
	if _, err := a.TakeOverExecute(ctx, p2, nil); err != nil {
		t.Fatal(err)
	}
	if boundTo(a, p.New, "admin") != nil {
		t.Fatal("new agent got the in-between role")
	}
	if boundTo(a, p.New, "vm-read") == nil {
		t.Fatal("new agent lost the recorded role")
	}
	a.StopAgent(p.New)
}

// A role revoked from the old agent between the tries must not be given
// silently: the plan lists it as not given (or leaves it out).
func TestRoleRevokedInBetweenIsNotGivenSilently(t *testing.T) {
	a, old := takeFix(t)
	ctx := context.Background()
	exp := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	// the first plan, as an earlier try left it, with a created new agent
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "vm-monitor-2", Kind: model.KindClaudeCode, Labels: map[string]string{TakeOverLabel: "vm-monitor"}, Managed: &model.ManagedSpec{Task: "x"}}); err != nil {
		t.Fatal(err)
	}
	if err := a.writeTakeOver(model.TakeOverRecord{OldID: old.ID, Old: "vm-monitor", New: "vm-monitor-2", Kind: model.KindClaudeCode,
		Roles: []model.TakeOverRole{{Name: "vm-read", Module: "fake", Expires: &exp}}, By: "t", At: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	// the owner revokes it from the old agent
	if err := a.Unbind("vm-monitor", "vm-read", ModeDelete); err != nil {
		t.Fatal(err)
	}
	p, err := a.TakeOver(ctx, "vm-monitor", TakeOverOpts{})
	if err != nil {
		t.Fatal(err)
	}
	given := false
	for _, r := range p.roles {
		if r.Name == "vm-read" {
			given = true
			if r.Expires == nil || r.Expires.After(exp) {
				t.Fatalf("expiry later than the record: %v", r.Expires)
			}
		}
	}
	if given && !strings.Contains(strings.Join(p.Warnings, "|"), "vm-read") {
		t.Fatalf("a role revoked from the old agent is given silently: %v", p.Warnings)
	}
}

func TestRoleRevokedAfterAFailureAtTheLastStepStillGivesRecordedOnes(t *testing.T) {
	// the take-over itself unbinds the old agent: a retry after that must still
	// give every recorded role (the record says the take-over removed it)
	a, old := takeFix(t)
	ctx := context.Background()
	p, _ := a.TakeOver(ctx, "vm-monitor", TakeOverOpts{})
	takeOverHook = func() { a.StartAgent("vm-monitor") }
	a.TakeOverExecute(ctx, p, nil)
	takeOverHook = nil
	a.StopAgent("vm-monitor")
	st, _ := a.Load()
	rec := st.TakeOverOf(old.ID)
	if rec == nil || len(rec.Removed) != 1 || rec.Removed[0] != "vm-read" {
		t.Fatalf("the unbind is recorded with it: %+v", rec)
	}
	p2, err := a.TakeOver(ctx, "vm-monitor", TakeOverOpts{})
	if err != nil || len(p2.roles) != 1 || p2.roles[0].Name != "vm-read" || len(p2.Warnings) > 0 && strings.Contains(strings.Join(p2.Warnings, "|"), "revoked") {
		t.Fatalf("%v %+v %v", err, p2.roles, p2.Warnings)
	}
}

func TestStaleTakeOverRecordGoesWithTheNewAgent(t *testing.T) {
	a, old := takeFix(t)
	ctx := context.Background()
	p, _ := a.TakeOver(ctx, "vm-monitor", TakeOverOpts{})
	takeOverHook = func() { a.StartAgent("vm-monitor") }
	a.TakeOverExecute(ctx, p, nil)
	takeOverHook = nil
	a.StopAgent("vm-monitor")
	if a.readTakeOver(old.ID) == nil {
		t.Fatal("record expected after the failed try")
	}
	if _, err := a.DeleteAgentWarn(p.New, ModeDelete); err != nil {
		t.Fatal(err)
	}
	if a.readTakeOver(old.ID) != nil {
		t.Fatal("deleting the new agent drops its record")
	}
}

func TestStateWithOnlyATakeOverIsFormat9(t *testing.T) {
	s := &model.State{TakeOvers: []*model.TakeOverRecord{{OldID: "ag_1", Old: "a", New: "b"}}}
	if v := s.FormatVersion(); v != 9 {
		t.Fatalf("format %d", v)
	}
}

func TestRevokeDeletesTheCopyAtOnce(t *testing.T) {
	a, _, nw := readersFix(t)
	a.GrantTranscripts("nw", "old")
	dir, _ := a.WS.AgentDir(nw.ID)
	st, _ := a.Load()
	a.prepareReadable(st, nw, dir, nil)
	copyDir := filepath.Join(a.WS.LocalPath("readable", nw.ID), "old")
	if _, err := os.Stat(copyDir); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RevokeTranscripts("nw", "old"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(copyDir); !os.IsNotExist(err) {
		t.Fatal("the copy must be gone right after the revoke")
	}
	if l := agentrun.ReadReadable(dir); len(l) != 0 {
		t.Fatalf("and its list entry: %+v", l)
	}
	a.RefreshReadable(nw.ID) // a refresh cannot bring it back
	if _, err := os.Stat(copyDir); !os.IsNotExist(err) {
		t.Fatal("a refresh recreated a revoked copy")
	}
}

func TestFailingRefreshWritesOneLineThenOneWhenItRecovers(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("needs hard links or symlinks")
	}
	a, old, nw := readersFix(t)
	a.GrantTranscripts("nw", "old")
	dir, _ := a.WS.AgentDir(nw.ID)
	st, _ := a.Load()
	a.prepareReadable(st, nw, dir, nil)
	td := filepath.Join(a.WS.LocalPath("agents", old.ID), "transcripts")
	os.Rename(td, td+".x")
	os.Symlink(td+".x", td)
	for i := 0; i < 3; i++ {
		a.RefreshReadable(nw.ID)
	}
	os.Remove(td)
	os.Rename(td+".x", td)
	a.RefreshReadable(nw.ID)
	a.RefreshReadable(nw.ID)
	st, _ = a.Load()
	failed, rec := 0, 0
	for _, e := range st.Audit {
		if e.Action == "transcripts.refresh-failed" {
			failed++
		}
		if e.Action == "transcripts.refresh-recovered" {
			rec++
		}
	}
	if failed != 1 || rec != 1 {
		t.Fatalf("failed=%d recovered=%d", failed, rec)
	}
}

func TestRetryExpiryNeverExceedsTheRecordedOne(t *testing.T) {
	a, old := takeFix(t)
	exp := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "vm-monitor-2", Kind: model.KindClaudeCode, Labels: map[string]string{TakeOverLabel: "vm-monitor"}, Managed: &model.ManagedSpec{Task: "x"}}); err != nil {
		t.Fatal(err)
	}
	if err := a.writeTakeOver(model.TakeOverRecord{OldID: old.ID, Old: "vm-monitor", New: "vm-monitor-2", Kind: model.KindClaudeCode,
		Roles: []model.TakeOverRole{{Name: "vm-read", Module: "fake", Expires: &exp}}, By: "t", At: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	p, err := a.TakeOver(context.Background(), "vm-monitor", TakeOverOpts{})
	if err != nil || len(p.roles) != 1 {
		t.Fatalf("%v %+v", err, p.roles)
	}
	if p.roles[0].Expires == nil || p.roles[0].Expires.After(exp) {
		t.Fatalf("expiry %v is later than the recorded %v", p.roles[0].Expires, exp)
	}
}
