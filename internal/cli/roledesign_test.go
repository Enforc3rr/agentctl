package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

type canned struct{ answer string }

func (canned) Name() string                                          { return "canned" }
func (c canned) Ask(context.Context, string, string) (string, error) { return c.answer, nil }

const designAnswer = `{"roles":[{"module":"clifake","name":"ro","description":"read","spec":{"perms":["read","bogus"]},"permissions":[{"id":"read","why":"reads"}]}]}`

func runDesign(t *testing.T, tty bool, stdin string, args ...string) (string, string, error) {
	t.Helper()
	assistTTY = func() bool { return tty }
	designBackendFn = func(app.AssistBackendOpts, *model.State) (app.AssistBackend, error) { return canned{designAnswer}, nil }
	t.Cleanup(func() { assistTTY = isTTY; designBackendFn = app.DesignBackend })
	var out, errb bytes.Buffer
	root := NewRoot()
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(append([]string{"--yes", "role", "design", "--module", "clifake"}, args...))
	err := root.Execute()
	return out.String(), errb.String(), err
}

func roleNames(t *testing.T) string {
	out, _, err := run(t, "role", "list")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRoleDesignNoTerminalCreatesNothing(t *testing.T) {
	setup(t)
	out, errb, err := runDesign(t, false, "", "things")
	if err != nil {
		t.Fatalf("%v\n%s", err, errb)
	}
	for _, want := range []string{"DROPPED bogus", "possibly made up", "- read: reads"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(roleNames(t), "ro ") {
		t.Fatal("role created without approval")
	}
}

func TestRoleDesignYesToCreate(t *testing.T) {
	setup(t)
	if _, errb, err := runDesign(t, false, "", "--yes-to-create", "--accept-warnings", "things"); err != nil {
		t.Fatalf("%v\n%s", err, errb)
	}
	if !strings.Contains(roleNames(t), "ro") {
		t.Fatal("role not created")
	}
}

func TestRoleDesignInteractiveEditThenCreate(t *testing.T) {
	setup(t)
	old := designEditFn
	designEditFn = func(text string) (string, error) {
		return strings.Replace(text, "name: ro", "name: ro-edited", 1), nil
	}
	t.Cleanup(func() { designEditFn = old })
	_, errb, err := runDesign(t, true, "e\nc\nyes\n", "things")
	if err != nil {
		t.Fatalf("%v\n%s", err, errb)
	}
	if !strings.Contains(roleNames(t), "ro-edited") {
		t.Fatalf("edited role missing:\n%s", roleNames(t))
	}
}

func TestRoleDesignCancelAndNoSend(t *testing.T) {
	setup(t)
	if _, _, err := runDesign(t, true, "q\n", "read-only things"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(roleNames(t), "ro ") {
		t.Fatal("created after quit")
	}
}

func TestRoleDesignYesToCreateRefusesWarnings(t *testing.T) {
	setup(t)
	_, errb, err := runDesign(t, false, "", "--yes-to-create", "things")
	if err == nil || !strings.Contains(errb, "--accept-warnings") {
		t.Fatalf("created a role with warnings: %v\n%s", err, errb)
	}
	if strings.Contains(roleNames(t), "ro ") {
		t.Fatal("role created")
	}
}

func TestRoleDesignReadOnlyFlags(t *testing.T) {
	setup(t)
	// read-only (from the words): the bare "read" id is not a known metadata read, so it is refused
	out, _, err := runDesign(t, false, "", "read-only things")
	if err != nil || !strings.Contains(out, "refused for a read-only request") {
		t.Fatalf("%v\n%s", err, out)
	}
	_, errb, _ := runDesign(t, false, "", "--no-read-only", "read-only things")
	if !strings.Contains(errb, "Read-only: no") {
		t.Fatalf("flag ignored: %s", errb)
	}
	if _, _, err := runDesign(t, false, "", "--read-only", "--no-read-only", "x"); err == nil {
		t.Fatal("both flags accepted")
	}
}
