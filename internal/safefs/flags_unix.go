//go:build !windows

package safefs

import "syscall"

const (
	readFlags   = syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	createFlags = syscall.O_NOFOLLOW
	appendFlags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK
)
