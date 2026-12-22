//go:build !windows

package app

import "syscall"

func killProc(pid int) { _ = syscall.Kill(pid, syscall.SIGKILL) }
