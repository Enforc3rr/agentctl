package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/app"
)

func TestAgentCredsNeedsItsRunNumber(t *testing.T) {
	setup(t)
	if _, _, err := run(t, "agent-creds", "ag_x"); err == nil || !strings.Contains(err.Error(), "agent start") {
		t.Fatalf("started by hand: %v", err)
	}
	// hidden: not in the command list
	out, _, _ := run(t, "--help")
	if strings.Contains(out, "agent-creds") {
		t.Fatal("agent-creds shows in help")
	}
}

func TestAgentListJSONHasRenewalField(t *testing.T) {
	setup(t)
	if _, _, err := run(t, "agent", "create", "plain", "--runtime", "none"); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "--json", "agent", "list")
	if err != nil || !strings.Contains(out, `"renewal": null`) {
		t.Fatalf("%v %s", err, out)
	}
	out, _, err = run(t, "--json", "agent", "show", "plain")
	if err != nil || !strings.Contains(out, `"renewal": null`) {
		t.Fatalf("%v %s", err, out)
	}
}

func TestRenewalLong(t *testing.T) {
	at := time.Date(2026, 12, 21, 9, 0, 0, 0, time.Local)
	for _, tc := range []struct {
		r    app.RenewalStatus
		want []string
	}{
		{app.RenewalStatus{State: app.RenewalOK, Next: at}, []string{"automatic, working; next at 09:00:00"}},
		{app.RenewalStatus{State: app.RenewalNeedsLogin, Message: "aws role prod: sign-in expired; the operator must sign in again", Error: "aws/prod: SSO expired", Fix: app.RenewalFixSignIn, Since: at}, []string{"NEEDS SIGN-IN since 09:00:00: aws role prod: sign-in expired", "detail: aws/prod: SSO expired", "fix: sign in again"}},
		{app.RenewalStatus{State: app.RenewalStopped, Message: "renewal stopped", Fix: "restart", Since: at}, []string{"STOPPED since", "fix: restart"}},
	} {
		got := renewalLong(&tc.r)
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("%+v: %q lacks %q", tc.r, got, w)
			}
		}
	}
}
