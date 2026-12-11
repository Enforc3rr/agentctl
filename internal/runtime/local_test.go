//go:build linux

package runtime

import (
	"os"
	"strconv"
	"testing"
)

func TestLocalPIDRejectsReusedPID(t *testing.T) {
	self := os.Getpid()
	st := procStart(self)
	if st == "" {
		t.Skip("no /proc start time")
	}
	if _, _, ok := localPID(strconv.Itoa(self) + ":" + st); !ok {
		t.Fatal("live process not recognised")
	}
	if _, _, ok := localPID(strconv.Itoa(self) + ":1"); ok {
		t.Fatal("pid with a different start time treated as the agent")
	}
	if _, _, ok := localPID(strconv.Itoa(self)); !ok {
		t.Fatal("old-format handle not accepted")
	}
}

func TestLocalPIDRefusesPID1(t *testing.T) {
	for _, h := range []string{"1", "1:5", "0", "-3"} {
		if _, _, ok := localPID(h); ok {
			t.Errorf("handle %q accepted", h)
		}
	}
}

func TestLocalUnverifiedHandleNotGroup(t *testing.T) {
	if _, verified, ok := localPID(strconv.Itoa(os.Getpid())); !ok || verified {
		t.Fatalf("old-format handle must be alive but unverified (group kill disabled)")
	}
}
