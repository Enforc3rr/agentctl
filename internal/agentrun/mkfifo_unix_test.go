//go:build !windows

package agentrun

import "syscall"

func syscallMkfifo(p string) error { return syscall.Mkfifo(p, 0o600) }
