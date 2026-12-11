package cli

import "testing"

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
