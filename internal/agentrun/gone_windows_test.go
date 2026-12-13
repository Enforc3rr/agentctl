//go:build windows

package agentrun

// gone is only used by tests that skip on Windows.
func gone(int) bool { return false }
