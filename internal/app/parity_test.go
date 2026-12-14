package app

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

func TestTeamAddRemove(t *testing.T) {
	a := newApp(t)
	id, _ := age.GenerateX25519Identity()
	if err := a.TeamAdd("bob", id.Recipient().String()); err != nil {
		t.Fatal(err)
	}
	if err := a.TeamAdd("bob", id.Recipient().String()); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("duplicate: %v", err)
	}
	if n := len(a.TeamList()); n != 2 {
		t.Fatalf("members = %d", n)
	}
	if _, _, err := a.TeamRemove("nobody"); err == nil {
		t.Error("removed a missing member")
	}
	if _, self, err := a.TeamRemove("bob"); err != nil || self {
		t.Errorf("remove bob: self=%v err=%v", self, err)
	}
	last := a.TeamList()[0].Name
	if _, _, err := a.TeamRemove(last); err == nil || !strings.Contains(err.Error(), "last member") {
		t.Errorf("last member: %v", err)
	}
}

func TestSecrets(t *testing.T) {
	a := newApp(t)
	if _, err := a.SetSecret("provider/anthropic", "x"); err == nil || !strings.Contains(err.Error(), "provider set") {
		t.Errorf("provider key: %v", err)
	}
	if _, err := a.SetSecret("k", "\n"); err == nil {
		t.Error("empty secret accepted")
	}
	if rot, err := a.SetSecret("k", "v1\n"); err != nil || rot {
		t.Fatalf("set: %v %v", rot, err)
	}
	if rot, err := a.SetSecret("k", "v2"); err != nil || !rot {
		t.Fatalf("rotate: %v %v", rot, err)
	}
	names, _ := a.SecretNames()
	if len(names) != 1 || names[0] != "k" {
		t.Errorf("names = %v", names)
	}
	st, _ := a.Load()
	for _, e := range st.Audit {
		if strings.Contains(e.Detail, "v1") || strings.Contains(e.Detail, "v2") {
			t.Errorf("secret value in the audit log: %+v", e)
		}
	}
	if err := a.RemoveSecret("k"); err != nil {
		t.Fatal(err)
	}
	if err := a.RemoveSecret("k"); err == nil {
		t.Error("removed twice")
	}
}

func TestFilterAudit(t *testing.T) {
	now := time.Now()
	es := []model.AuditEntry{
		{Time: now.Add(-48 * time.Hour), Action: "bind", Target: "a1/r"},
		{Time: now.Add(-2 * time.Hour), Action: "agent.create", Target: "a1"},
		{Time: now.Add(-time.Hour), Action: "bind", Target: "a2/r"},
		{Time: now, Action: "secret.set", Target: "k"},
	}
	cases := []struct {
		f    AuditFilter
		want int
	}{
		{AuditFilter{}, 4},
		{AuditFilter{Agent: "a1"}, 2},
		{AuditFilter{Action: "bind"}, 2},
		{AuditFilter{Since: 3 * time.Hour}, 3},
		{AuditFilter{Limit: 1}, 1},
		{AuditFilter{Agent: "a1", Action: "bind", Since: time.Hour}, 0},
	}
	for i, c := range cases {
		if got := FilterAudit(es, c.f, now); len(got) != c.want {
			t.Errorf("case %d: %d entries, want %d", i, len(got), c.want)
		}
	}
	if got := FilterAudit(es, AuditFilter{Limit: 1}, now); got[0].Action != "secret.set" {
		t.Errorf("limit keeps the newest, got %s", got[0].Action)
	}
}

func TestSyncCheckAndApply(t *testing.T) {
	a := newApp(t)
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "b1", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateRole("zr", "fake", "", map[string]any{"perms": []any{"read"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Bind("b1", "zr", ""); err != nil {
		t.Fatal(err)
	}
	rows, err := a.SyncCheck("", "")
	if err != nil || len(rows) != 1 || rows[0].Status != DriftInSync {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	if _, err := a.SyncCheck("nope", ""); err == nil {
		t.Error("a mistyped role passed")
	}
	if err := a.SyncApply("b1", "zr", rows[0].Changes); err != nil {
		t.Errorf("apply: %v", err)
	}
	// a plan that no longer matches is not applied; the new plan comes back
	stale := []module.Change{{Op: "create", Resource: "something-else"}}
	var pc *PlanChangedError
	if err := a.SyncApply("b1", "zr", stale); !errors.As(err, &pc) {
		t.Errorf("stale plan: %v", err)
	}
	if err := a.SyncApply("b1", "missing", nil); err == nil {
		t.Error("applied a missing role")
	}
}

func TestPluginInfosAndTrustHash(t *testing.T) {
	a := newApp(t)
	dir := a.moduleDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Discovery only hashes the file, it never runs it; on Windows a plugin
	// must be named *.exe (the other plugin tests skip there: they need sh).
	p := dir + "/agentctl-module-demo"
	if runtime.GOOS == "windows" {
		p += ".exe"
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	infos := a.PluginInfos()
	if len(infos) != 1 || infos[0].Trusted || !infos[0].InWork || infos[0].SHA256 == "" {
		t.Fatalf("infos = %+v", infos)
	}
	if _, err := a.TrustModuleHash("demo", strings.Repeat("0", 64)); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Errorf("a wrong hash was trusted: %v", err)
	}
	if _, err := a.TrustModuleHash("demo", infos[0].SHA256); err != nil {
		t.Fatal(err)
	}
	if got := a.PluginInfos(); !got[0].Trusted {
		t.Error("not trusted after trusting")
	}
}

func TestAgentLogsNone(t *testing.T) {
	a := newApp(t)
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "b1", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	if s, err := a.AgentLogs("b1", 100); err != nil || s != "" {
		t.Errorf("logs = %q, %v", s, err)
	}
	if _, err := a.AgentLogs("zzz", 100); err == nil {
		t.Error("no error for a missing agent")
	}
}
