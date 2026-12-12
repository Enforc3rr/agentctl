package cli

import (
	"errors"
	"strings"
	"testing"
)

func TestChoiceKey(t *testing.T) {
	for in, want := range map[string]string{
		"delete: remove them from the cloud":                 "delete",
		"keep:   keep them as orphans a new agent can adopt": "keep",
		"cancel": "cancel",
		"":       "",
	} {
		if got := choiceKey(in); got != want {
			t.Errorf("choiceKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// creds must exit non-zero when a binding's credentials could not be issued,
// in every output mode (--write and --json used to exit 0).
func TestCredsFailureExitsNonZero(t *testing.T) {
	setup(t)
	for _, args := range [][]string{
		{"agent", "create", "cf", "--runtime", "none"},
		{"role", "create", "cr", "-m", "clifake", "--set", "perms=[read]"},
		{"bind", "cf", "cr"},
	} {
		if _, _, err := run(t, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	cliFakeCredErr = errors.New("sts is down")
	for _, extra := range [][]string{{}, {"--write"}, {"--format", "json"}, {"--format", "dotenv"}} {
		_, _, err := run(t, append([]string{"creds", "cf"}, extra...)...)
		if err == nil {
			t.Errorf("creds %v exited 0 although issuing failed", extra)
		}
	}
}

func TestCredsWritePartialMessage(t *testing.T) {
	setup(t)
	for _, args := range [][]string{
		{"agent", "create", "pw", "--runtime", "none"},
		{"role", "create", "pr", "-m", "clifake", "--set", "perms=[read]"},
		{"bind", "pw", "pr"},
	} {
		if _, _, err := run(t, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	cliFakeCredErr = errors.New("sts is down")
	out, _, err := run(t, "creds", "pw", "--write")
	if err == nil || !strings.Contains(out, "Wrote credentials for 0 of 1 binding(s)") || !strings.Contains(out, "sts is down") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	cliFakeCredErr = nil
	out, _, err = run(t, "creds", "pw", "--write")
	if err != nil || strings.Contains(out, " of ") {
		t.Fatalf("out=%q err=%v", out, err)
	}
}
