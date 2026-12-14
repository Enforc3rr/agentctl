//go:build darwin || freebsd || netbsd || openbsd

package tui

import (
	"os"
	"syscall"
)

// redirectStderr points file descriptor 2 at f; the returned function puts
// back what it was. os.Stderr keeps wrapping fd 2, so nothing else changes.
func redirectStderr(f *os.File) (func(), error) {
	saved, err := syscall.Dup(2)
	if err != nil {
		return nil, err
	}
	if err := syscall.Dup2(int(f.Fd()), 2); err != nil {
		syscall.Close(saved)
		return nil, err
	}
	return func() {
		_ = syscall.Dup2(saved, 2)
		syscall.Close(saved)
	}, nil
}
