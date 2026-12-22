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
