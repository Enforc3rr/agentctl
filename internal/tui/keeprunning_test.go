package tui

import (
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/keep"
)

func TestAgentPageShowsKeepRunningAndRestarts(t *testing.T) {
	m, st := alertPreview(t, 140, 40)
	ag := st.Agents[0]
	if ag.Managed == nil {
		t.Skip("sample agent is not managed")
	}
	m.PreviewDetail(ag.ID, nil)
	v := stripANSI(m.View())
	for _, want := range []string{"Keep running", "[x] on", "restart after a crash or a reboot", "keep-running install"} {
		if !strings.Contains(v, want) {
			t.Errorf("page lacks %q:\n%s", want, v)
		}
	}
	// a restart list and a down reason, as the mockup shows them
	m.detail.keep.History = []keep.Record{{Reason: keep.ReasonReboot, OK: true, After: "40s"}}
	m.detail.keep.State, m.detail.keep.Message, m.detail.keep.Fix = "down", "the AI provider refused the sign-in", "store a new token"
	v = stripANSI(m.View())
	for _, want := range []string{"Restarts", "server reboot", "back after 40s", "! the AI provider refused the sign-in", "what to do: store a new token"} {
		if !strings.Contains(v, want) {
			t.Errorf("page lacks %q:\n%s", want, v)
		}
	}
	for _, l := range strings.Split(v, "\n") {
		if len([]rune(l)) > 142 {
			t.Errorf("line too wide: %q", l)
		}
	}
}
