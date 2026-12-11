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
	if _, ok := localPID(strconv.Itoa(self) + ":" + st); !ok {
		t.Fatal("live process not recognised")
	}
	if _, ok := localPID(strconv.Itoa(self) + ":1"); ok {
		t.Fatal("pid with a different start time treated as the agent")
	}
	if _, ok := localPID(strconv.Itoa(self)); !ok {
		t.Fatal("old-format handle not accepted")
	}
}
