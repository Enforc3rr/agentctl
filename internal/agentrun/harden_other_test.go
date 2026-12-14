//go:build !linux

package agentrun

func syscallSetDumpable(uintptr) {}
