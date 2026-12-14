//go:build windows

package tui

import (
	"syscall"
	"testing"
)

// syscallWrite2 writes to the process's standard error handle (what children
// and the runtime use), bypassing os.Stderr's value. Windows has no fixed
// descriptor 2, so the handle is looked up.
func syscallWrite2(t *testing.T, s string) {
	t.Helper()
	h, err := syscall.GetStdHandle(syscall.STD_ERROR_HANDLE)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := syscall.Write(h, []byte(s)); err != nil {
		t.Fatal(err)
	}
}
