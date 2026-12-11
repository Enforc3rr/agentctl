package model

import "testing"

func TestValidID(t *testing.T) {
	for _, id := range []string{NewID("ag"), NewID("ro"), NewID("bi"), NewID("or")} {
		if !ValidID(id) {
			t.Errorf("%s rejected", id)
		}
	}
	for _, id := range []string{"", "ag_", "../../etc", "ag_../../x", "ag_0123abcz", "AG_0123abcd", "ag_0123abcd/x"} {
		if ValidID(id) {
			t.Errorf("%q accepted", id)
		}
	}
}

func TestValidateRejectsTraversal(t *testing.T) {
	s := New()
	s.Agents = append(s.Agents, &Agent{ID: "../../../tmp", Name: "a"})
	if s.Validate() == nil {
		t.Fatal("traversal id accepted")
	}
}
