package model

import "testing"

func TestNoRestartRaisesTheFormatOnlyWhenOff(t *testing.T) {
	st := New()
	st.Agents = []*Agent{{ID: "ag_1", Name: "a", Managed: &ManagedSpec{Task: "t"}}}
	if v := st.FormatVersion(); v != 3 {
		t.Fatalf("keep running is on by default and must not raise the format: %d", v)
	}
	if !st.Agents[0].Managed.KeepsRunning() {
		t.Fatal("default must be on")
	}
	st.Agents[0].Managed.NoRestart = true
	if v := st.FormatVersion(); v != 8 {
		t.Fatalf("off must be format 7 so an older build cannot drop it: %d", v)
	}
	if st.Agents[0].Managed.KeepsRunning() {
		t.Fatal("off")
	}
	var nilSpec *ManagedSpec
	if nilSpec.KeepsRunning() {
		t.Fatal("an agent without a managed spec is never restarted")
	}
}

func TestReadersRaiseTheFormatAndFollowTheirAgents(t *testing.T) {
	st := New()
	st.Agents = []*Agent{{ID: "ag_aaaaaaaa", Name: "old"}, {ID: "ag_bbbbbbbb", Name: "new"}}
	if v := st.FormatVersion(); v != 2 {
		t.Fatalf("no grants must stay at 2: %d", v)
	}
	st.Readers = []*TranscriptGrant{{ID: "tg_00000001", Reader: "ag_bbbbbbbb", Source: "ag_aaaaaaaa"}}
	if v := st.FormatVersion(); v != 9 {
		t.Fatalf("a grant needs format 9: %d", v)
	}
	if st.Grant("ag_bbbbbbbb", "ag_aaaaaaaa") == nil || len(st.ReadersOf("ag_aaaaaaaa")) != 1 || len(st.SourcesOf("ag_bbbbbbbb")) != 1 {
		t.Fatal("lookups")
	}
	st.RemoveAgent("ag_aaaaaaaa")
	if len(st.Readers) != 0 {
		t.Fatal("a grant on a deleted source (not archived) must go")
	}
	st.Readers = []*TranscriptGrant{{ID: "tg_00000001", Reader: "ag_bbbbbbbb", Source: "ag_aaaaaaaa", Archived: true, SourceName: "old"}}
	st.RemoveAgent("ag_cccccccc")
	if len(st.Readers) != 1 || st.Validate() != nil {
		t.Fatal("an archived grant stays and is valid")
	}
}
