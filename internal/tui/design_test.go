package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// dsgnFake validates that perms is not empty and removes ids properly.
type dsgnFake struct{ editFake }

func init() { module.Register(dsgnFake{}) }

func (dsgnFake) Info() module.Info {
	return module.Info{Name: "zzzdsgn", RoleSpec: []module.Field{{Name: "perms", Type: "[]string"}}}
}
func (dsgnFake) ValidateRole(_ *module.Env, s map[string]any) error {
	if len(module.StrList(s, "perms")) == 0 {
		return context.Canceled
	}
	return nil
}
func (dsgnFake) RemovePermissions(s map[string]any, ids []string) (map[string]any, error) {
	left, _ := module.RemoveFromList(module.StrList(s, "perms"), ids)
	o := module.CopySpec(s)
	module.SetList(o, "perms", left)
	return o, nil
}

const tuiDesignAnswer = `{"roles":[{"module":"zzzdsgn","name":"r-ro","description":"d","spec":{"perms":["read","made-up"]},"permissions":[{"id":"read","why":"reads"}]}]}`

func designSetup(t *testing.T, b *tuiScripted) *Model {
	t.Helper()
	a := setup(t)
	old := designBackendFn
	designBackendFn = func(*model.State) (app.AssistBackend, error) { return b, nil }
	t.Cleanup(func() { designBackendFn = old })
	m := start(t, a)
	press(t, m, "R")
	press(t, m, "g")
	if m.screen != scrDesign {
		t.Fatalf("g did not open the designer: %s", m.screen)
	}
	return m
}

func TestDesignTUIHappyPath(t *testing.T) {
	b := &tuiScripted{answers: []string{tuiDesignAnswer}}
	m := designSetup(t, b)
	typeText(t, m, "some things")
	press(t, m, "enter")
	wantIn(t, m.View(), "Ready to send", "Read-only: no")
	if len(b.sent) != 0 {
		t.Fatal("sent before the user said so")
	}
	press(t, m, "enter")
	v := m.View()
	wantIn(t, v, "r-ro", "reads", "dropped made-up", "possibly made up")
	if st, _ := m.app.Load(); len(st.Roles) != 0 {
		t.Fatal("created before c")
	}
	press(t, m, "c")
	// "read" is a bare id, not a known metadata read: a warning to accept with a second c
	wantIn(t, m.View(), "Press c again")
	if st, _ := m.app.Load(); len(st.Roles) != 0 {
		t.Fatal("created without accepting the warning")
	}
	press(t, m, "c")
	if st, _ := m.app.Load(); len(st.Roles) != 1 || st.Roles[0].Name != "r-ro" {
		t.Fatalf("roles: %+v", st.Roles)
	}
	wantIn(t, m.View(), "(created)")
}

func TestDesignTUIErrorPathAndEdit(t *testing.T) {
	// backend failure returns to the prompt with the error
	m := designSetup(t, &tuiScripted{err: context.DeadlineExceeded})
	typeText(t, m, "anything")
	press(t, m, "enter", "enter")
	wantIn(t, m.View(), "deadline exceeded")

	// an invalid role cannot be created; editing fixes it
	b := &tuiScripted{answers: []string{`{"roles":[{"module":"zzzdsgn","name":"bad","spec":{"perms":[]}}]}`}}
	m = designSetup(t, b)
	typeText(t, m, "something")
	press(t, m, "enter", "enter")
	press(t, m, "c")
	wantIn(t, m.View(), "cannot be created")
	if st, _ := m.app.Load(); len(st.Roles) != 0 {
		t.Fatal("invalid role created")
	}
	press(t, m, "e")
	if m.form == nil {
		t.Fatal("no edit form")
	}
	m.form.fields[2].in.SetValue(`{"perms":["read"]}`)
	press(t, m, "ctrl+s")
	if st, _ := m.app.Load(); len(st.Roles) != 0 {
		t.Fatal("edit created the role")
	}
	press(t, m, "c", "c")
	if st, _ := m.app.Load(); len(st.Roles) != 1 || !strings.Contains(m.View(), "created") {
		t.Fatalf("not created after edit:\n%s", m.View())
	}
}

func TestDesignTUIReadOnlyToggleRefuses(t *testing.T) {
	b := &tuiScripted{answers: []string{tuiDesignAnswer}}
	m := designSetup(t, b)
	typeText(t, m, "some things")
	press(t, m, "enter")
	wantIn(t, m.View(), "Read-only: no")
	press(t, m, "r")
	wantIn(t, m.View(), "Read-only: yes")
	press(t, m, "enter")
	wantIn(t, m.View(), "refused for a read-only request")
	press(t, m, "c")
	wantIn(t, m.View(), "cannot be created")
	if st, _ := m.app.Load(); len(st.Roles) != 0 {
		t.Fatal("a refused role was created")
	}
	if !strings.Contains(b.sent[0], "Read-only: yes") {
		t.Error("the toggle was not sent")
	}
}
