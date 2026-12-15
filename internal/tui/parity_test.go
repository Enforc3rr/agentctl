package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

func TestFuzzyScore(t *testing.T) {
	if _, ok := fuzzyScore("Team: members", "tm"); !ok {
		t.Error("tm should match Team")
	}
	if _, ok := fuzzyScore("Team: members", "xyz"); ok {
		t.Error("xyz matched")
	}
	a, _ := fuzzyScore("Secrets: set a secret", "secret")
	b, _ := fuzzyScore("Agent: stop everything else", "secret")
	if b != 0 && a <= b {
		t.Errorf("a prefix match should rank first: %d vs %d", a, b)
	}
	if got := matchActions("zzzzqq"); len(got) != 0 {
		t.Errorf("matches = %v", got)
	}
}

func TestPaletteOpensScreensAndShowsKeys(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "alpha-agent", "none")
	m := start(t, a)
	press(t, m, ":")
	v := m.View()
	wantIn(t, v, "type to filter actions", "Doctor", "Secrets", "palette", "audit")
	// The unfiltered list is longer than one screen, so find Team by filtering.
	typeText(t, m, "team")
	wantIn(t, m.View(), "Team: members")
	press(t, m, "backspace", "backspace", "backspace", "backspace")
	typeText(t, m, "secr")
	v = m.View()
	wantIn(t, v, "Secrets: list, set, remove", "K")
	wantNotIn(t, v, "Doctor: check")
	press(t, m, "enter")
	if m.screen != scrSecrets {
		t.Fatalf("screen = %v", m.screen)
	}
	press(t, m, "esc", "ctrl+p")
	typeText(t, m, "qqqq")
	wantIn(t, m.View(), "No action matches")
	press(t, m, "enter") // nothing selected: stays
	if m.screen != scrPalette {
		t.Fatalf("enter on no match left the palette: %v", m.screen)
	}
	press(t, m, "esc")
	if m.screen != scrAgents {
		t.Fatalf("esc: %v", m.screen)
	}
}

func TestPaletteNotInFormsOrText(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "n") // new agent form: ":" is text
	press(t, m, ":")
	if m.screen == scrPalette {
		t.Fatal("palette opened over a form")
	}
	press(t, m, "esc", "/") // filter input has focus
	press(t, m, ":")
	if m.screen == scrPalette {
		t.Fatal("palette opened while typing a filter")
	}
}

func TestTeamScreen(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "T")
	wantIn(t, m.View(), "team", a.WS.PublicKey(), "(you)", "tester")
	// error path: not a key
	press(t, m, "a")
	typeText(t, m, "bob")
	press(t, m, "tab")
	typeText(t, m, "not-a-key")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "not an age public key")
	// happy path
	id, _ := age.GenerateX25519Identity()
	m.form.fields[1].in.SetValue(id.Recipient().String())
	press(t, m, "ctrl+s")
	if m.form != nil {
		t.Fatalf("form still open: %s", m.form.err)
	}
	wantIn(t, m.View(), "bob", "Added bob")
	// remove: cancel first, then confirm
	press(t, m, "down", "x")
	wantIn(t, m.View(), "Remove bob?")
	press(t, m, "n")
	if len(a.TeamList()) != 2 {
		t.Fatal("cancel removed a member")
	}
	press(t, m, "x", "y")
	if len(a.TeamList()) != 1 {
		t.Fatalf("members = %v", a.TeamList())
	}
	// removing yourself: refused as the last member
	press(t, m, "x")
	wantIn(t, m.View(), "you are the last member")
	if m.modal != nil || m.form != nil {
		t.Fatal("a dialog opened for the last member")
	}
}

func TestTeamRemoveYourselfNeedsYourName(t *testing.T) {
	a := setup(t)
	id, _ := age.GenerateX25519Identity()
	if err := a.TeamAdd("bob", id.Recipient().String()); err != nil {
		t.Fatal(err)
	}
	m := start(t, a)
	press(t, m, "T")
	press(t, m, "x") // the first row is you (tester)
	wantIn(t, m.View(), "Remove YOURSELF", "NOT be able to open", "tester")
	press(t, m, "y") // not a confirmation: the letters go into the field
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "not your name")
	if len(a.TeamList()) != 2 {
		t.Fatal("removed on a wrong name")
	}
	press(t, m, "esc")
	if len(a.TeamList()) != 2 {
		t.Fatal("esc removed")
	}
	press(t, m, "x")
	typeText(t, m, "tester")
	press(t, m, "ctrl+s")
	if got := a.TeamList(); len(got) != 1 || got[0].Name != "bob" {
		t.Fatalf("members = %v", got)
	}
}

func TestSecretsScreenMasksValues(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "K")
	wantIn(t, m.View(), "No secrets yet")
	press(t, m, "n")
	typeText(t, m, "gh-pat")
	press(t, m, "tab")
	typeText(t, m, "hunter2-very-secret")
	v := m.View()
	wantNotIn(t, v, "hunter2")
	wantIn(t, v, "•")
	press(t, m, "ctrl+s")
	v = m.View()
	wantIn(t, v, "gh-pat", "set", "Stored secret gh-pat")
	wantNotIn(t, v, "hunter2")
	st, _ := a.Load()
	if st.Secrets["gh-pat"] != "hunter2-very-secret" {
		t.Fatalf("secret not stored")
	}
	// error path: provider keys belong elsewhere
	press(t, m, "n")
	typeText(t, m, "provider/openai")
	press(t, m, "tab")
	typeText(t, m, "sk-abc")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "provider set")
	wantNotIn(t, m.View(), "sk-abc")
	press(t, m, "esc")
	// remove asks first
	press(t, m, "x")
	wantIn(t, m.View(), "Remove secret gh-pat?")
	press(t, m, "n")
	if names, _ := a.SecretNames(); len(names) != 1 {
		t.Fatal("cancel removed the secret")
	}
	press(t, m, "x", "y")
	if names, _ := a.SecretNames(); len(names) != 0 {
		t.Fatalf("names = %v", names)
	}
}

func TestDoctorScreen(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "H")
	wantIn(t, m.View(), "doctor", "STATUS", "workspace", "identity", "failure")
	press(t, m, "esc")
	if m.screen != scrAgents {
		t.Fatal("esc")
	}
}

func TestSyncScreenAndExpire(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "alpha-agent", "none")
	mustRole(t, a, "echo-read", "echo:read")
	m := start(t, a)
	press(t, m, "Y")
	wantIn(t, m.View(), "No bindings to check")
	if _, err := a.Bind("alpha-agent", "echo-read", ""); err != nil {
		t.Fatal(err)
	}
	press(t, m, "r")
	wantIn(t, m.View(), "alpha-agent", "echo-read", "in_sync", "0 of 1")
	press(t, m, "a")
	wantIn(t, m.View(), "already in sync")
	press(t, m, "e")
	wantIn(t, m.View(), "No expired bindings")
	// an expired binding is listed and removed only after a yes
	if err := a.WS.Update(func(st *model.State) error {
		past := time.Now().Add(-time.Hour)
		st.Bindings[0].ExpiresAt = &past
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	press(t, m, "r")
	wantIn(t, m.View(), "expired")
	press(t, m, "a")
	wantIn(t, m.View(), "is expired")
	press(t, m, "e")
	wantIn(t, m.View(), "Remove expired bindings", "alpha-agent / echo-read")
	press(t, m, "n")
	if st, _ := a.Load(); len(st.Bindings) != 1 {
		t.Fatal("cancel removed the binding")
	}
	press(t, m, "e", "y")
	if st, _ := a.Load(); len(st.Bindings) != 0 {
		t.Fatalf("bindings = %d", len(st.Bindings))
	}
}

func TestOrphansScreen(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "O")
	wantIn(t, m.View(), "orphans", "No orphans")
	press(t, m, "p") // nothing selected: no modal
	if m.modal != nil {
		t.Fatal("purge modal with no orphan")
	}
	press(t, m, "q")
}

func TestOrphansPurge(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "alpha-agent", "none")
	mustRole(t, a, "echo-read", "echo:read")
	if _, err := a.Bind("alpha-agent", "echo-read", ""); err != nil {
		t.Fatal(err)
	}
	if err := a.Unbind("alpha-agent", "echo-read", app.ModeKeep); err != nil {
		t.Fatal(err)
	}
	if st, _ := a.Load(); len(st.Orphans) == 0 {
		t.Skip("the echo plugin leaves no resources to orphan")
	}
	m := start(t, a)
	press(t, m, "O")
	wantIn(t, m.View(), "echo-read", "alpha-agent")
	press(t, m, "p")
	wantIn(t, m.View(), "Purge")
	press(t, m, "n")
	if st, _ := a.Load(); len(st.Orphans) != 1 {
		t.Fatal("cancel purged")
	}
	press(t, m, "p", "y")
	if st, _ := a.Load(); len(st.Orphans) != 0 {
		t.Fatal("not purged")
	}
}

func TestPluginsTrust(t *testing.T) {
	a := setup(t)
	src, _ := os.ReadFile(filepath.Join(a.WS.Dir, "modules", "agentctl-module-echo"))
	p := filepath.Join(a.WS.Dir, "modules", "agentctl-module-second")
	if err := os.WriteFile(p, src, 0o755); err != nil {
		t.Fatal(err)
	}
	m := start(t, a)
	press(t, m, "I")
	wantIn(t, m.View(), "echo", "second", "trusted", "no")
	// select "second" (sorted after echo) and look at the modal
	press(t, m, "down", "t")
	wantIn(t, m.View(), "Trust plugin second?", "path:", "sha256:")
	press(t, m, "n")
	for _, pi := range a.PluginInfos() {
		if pi.Name == "second" && pi.Trusted {
			t.Fatal("cancel trusted the plugin")
		}
	}
	// error path: the file changes while the modal is open
	press(t, m, "t")
	if err := os.WriteFile(p, append(src, []byte("\n# changed\n")...), 0o755); err != nil {
		t.Fatal(err)
	}
	press(t, m, "y")
	wantIn(t, m.View(), "changed since you looked")
	// happy path
	press(t, m, "t", "y")
	wantIn(t, m.View(), "Trusted plugin second")
	press(t, m, "t")
	wantIn(t, m.View(), "already trusted")
}

func TestRolesDeleteBindAndEdit(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "alpha-agent", "none")
	mustRole(t, a, "echo-read", "echo:read")
	mustRole(t, a, "echo-two", "echo:read")
	m := start(t, a)
	press(t, m, "R", "b")
	wantIn(t, m.View(), "Bind echo-read to which agent?", "alpha-agent")
	press(t, m, "enter")
	wantIn(t, m.View(), "Bind alpha-agent to echo-read")
	press(t, m, "y")
	// error path: a bound role cannot be deleted
	press(t, m, "d")
	wantIn(t, m.View(), "Delete role echo-read?")
	press(t, m, "y")
	wantIn(t, m.View(), "unbind first")
	// edit: add a permission (happy), then remove one the role lacks (error)
	press(t, m, "e")
	wantIn(t, m.View(), "Edit permissions of echo-read")
	typeText(t, m, "echo:write")
	press(t, m, "ctrl+s")
	if m.form != nil {
		t.Fatalf("form still open: %s", m.form.err)
	}
	wantIn(t, m.View(), "Edited echo-read", "run sync")
	press(t, m, "e", "tab")
	typeText(t, m, "echo:nothere")
	press(t, m, "ctrl+s")
	if m.form == nil || m.form.err == "" {
		t.Fatalf("expected an error on the form, flash=%q", m.flash)
	}
	press(t, m, "esc")
	// delete an unbound role: cancel, then confirm
	press(t, m, "down", "d", "n")
	if _, err := a.Load(); err != nil {
		t.Fatal(err)
	}
	st, _ := a.Load()
	if len(st.Roles) != 2 {
		t.Fatal("cancel deleted a role")
	}
	press(t, m, "d", "y")
	st, _ = a.Load()
	if len(st.Roles) != 1 {
		t.Fatalf("roles = %d", len(st.Roles))
	}
}

func TestAuditFilter(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "alpha-agent", "none")
	mustAgent(t, a, "beta-agent", "none")
	m := start(t, a)
	press(t, m, "a")
	wantIn(t, m.View(), "alpha-agent", "beta-agent")
	press(t, m, "f")
	typeText(t, m, "beta-agent")
	press(t, m, "tab", "tab")
	typeText(t, m, "zzz")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "positive duration") // error path
	m.form.fields[2].in.SetValue("24h")
	press(t, m, "ctrl+s")
	v := m.View()
	wantIn(t, v, "beta-agent")
	wantNotIn(t, v, "alpha-agent")
	press(t, m, "x")
	wantIn(t, m.View(), "alpha-agent")
	press(t, m, "f", "tab", "tab", "tab")
	typeText(t, m, "x")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "whole number")
}

func TestAgentActionsFromPalette(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "alpha-agent", "none")
	m := start(t, a)
	// error path: a stopped agent has no token to rotate
	press(t, m, ":")
	typeText(t, m, "rotate")
	press(t, m, "enter")
	wantIn(t, m.View(), "no control token")
	// revoke asks first
	press(t, m, ":")
	typeText(t, m, "revoke")
	press(t, m, "enter")
	wantIn(t, m.View(), "Revoke alpha-agent?")
	press(t, m, "n")
	press(t, m, ":")
	typeText(t, m, "revoke")
	press(t, m, "enter", "y")
	wantIn(t, m.View(), "Revoked")
	// logs viewer
	press(t, m, ":")
	typeText(t, m, "show logs")
	press(t, m, "enter")
	if m.screen != scrLogs {
		t.Fatalf("screen = %v", m.screen)
	}
	wantIn(t, m.View(), "logs", "alpha-agent")
	press(t, m, "esc")
	// unused permissions viewer
	press(t, m, ":")
	typeText(t, m, "unused")
	press(t, m, "enter")
	wantIn(t, m.View(), "unused permissions", "holds no roles")
	press(t, m, "esc")
	// the agent picker appears on screens with no selected agent
	press(t, m, "R", ":")
	typeText(t, m, "show logs")
	press(t, m, "enter")
	wantIn(t, m.View(), "which agent?", "alpha-agent")
	press(t, m, "esc")
	// credential files
	press(t, m, "esc", ":")
	typeText(t, m, "credential")
	press(t, m, "enter")
	wantIn(t, m.View(), "Wrote credentials")
	if strings.Contains(m.View(), "AGENTCTL_AGENT_TOKEN=") {
		t.Fatal("credential values on screen")
	}
}

func TestUsageLinesNeverUsed(t *testing.T) {
	used := time.Now().Add(-time.Hour)
	lines := usageLines([]app.UsageReport{{Module: "echo", Role: "r", Rows: []app.UsageRow{
		{Permission: "echo:never", Unused: true},
		{Permission: "echo:used", LastUsed: &used},
	}}})
	out := strings.Join(lines, "\n")
	wantIn(t, out, "echo:never", "never used", "echo:used", "used "+used.Local().Format("2006-01-02"))
}

func TestRefreshAllAsksFirst(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, ":")
	typeText(t, m, "refresh cred")
	press(t, m, "enter")
	wantIn(t, m.View(), "Refresh all running agents?", "rotates")
	press(t, m, "n")
	if m.busy != "" {
		t.Fatal("cancel refreshed")
	}
	press(t, m, ":")
	typeText(t, m, "refresh cred")
	press(t, m, "enter", "y")
	wantIn(t, m.View(), "Refreshed 0 running agent(s)")
}

func TestPaletteRoleActionsPickTheRoleNow(t *testing.T) {
	a := setup(t)
	mustRole(t, a, "echo-one", "echo:read")
	mustRole(t, a, "echo-two", "echo:read")
	m := start(t, a)
	press(t, m, "R", "down") // cursor on echo-two ... then leave the screen
	press(t, m, "esc", ":")
	typeText(t, m, "role: delete")
	press(t, m, "enter")
	wantIn(t, m.View(), "Which role?", "echo-one", "echo-two") // asked, not guessed
	press(t, m, "enter")                                       // picks echo-one
	wantIn(t, m.View(), "Delete role echo-one?")
	press(t, m, "n")
	// on the roles screen the selected row is used
	press(t, m, "R", "down", ":")
	typeText(t, m, "role: delete")
	press(t, m, "enter")
	wantIn(t, m.View(), "Delete role echo-two?")
}

func TestSyncApplyReplansWhenPlanChanged(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "alpha-agent", "none")
	mustRole(t, a, "echo-read", "echo:read")
	if _, err := a.Bind("alpha-agent", "echo-read", ""); err != nil {
		t.Fatal(err)
	}
	m := start(t, a)
	press(t, m, "Y")
	// a stale plan stands in for "the cloud changed after the user looked"
	m.syncConfirm("Sync", "alpha-agent", "echo-read", []module.Change{{Op: "create", Resource: "stale"}}, false)
	press(t, m, "y")
	wantIn(t, m.View(), "plan changed", "Apply these changes?")
	if m.modal == nil {
		t.Fatal("no new plan modal")
	}
}

// No key may open two screens from the same screen, and none may shadow a
// key the agents screen handles itself.
func TestNoOpenKeyBoundTwice(t *testing.T) {
	seen := map[string]screen{}
	for _, s := range sortedScreens() {
		for _, k := range s.Keys() {
			from := k.From
			if from == "" {
				from = scrAgents
			}
			id := string(from) + "/" + k.Key
			if other, dup := seen[id]; dup {
				t.Errorf("key %q from %s opens both %s and %s", k.Key, from, other, s.ID())
			}
			seen[id] = s.ID()
			if from == scrAgents {
				switch k.Key {
				case "n", "s", "x", "e", "d", "/", "r", "g", "G", "j", "k", "q", "?", ":":
					t.Errorf("open key %q of %s shadows a key of the agents screen", k.Key, s.ID())
				}
			}
		}
	}
}
