//go:build windows

package cli

// Only used by tests that skip on Windows.
func procGone(int) bool { return false }

func killPID(int) {}
