//go:build !linux

package agentrun

// HardenProcess does nothing outside Linux (agents in docker run Linux).
func HardenProcess() error { return nil }

// Dumpable is -1 outside Linux.
func Dumpable() int { return -1 }
