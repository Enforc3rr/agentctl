//go:build !windows

package tui

import (
	"os"
	"testing"
)

// syscallWrite2 writes to the stderr file descriptor, bypassing os.Stderr's value.
func syscallWrite2(t *testing.T, s string) {
	t.Helper()
	f := os.NewFile(2, "stderr")
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}
