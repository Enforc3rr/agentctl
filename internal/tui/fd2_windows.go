//go:build windows

package tui

import (
	"os"
	"syscall"
)

var setStdHandle = syscall.NewLazyDLL("kernel32.dll").NewProc("SetStdHandle")

const stdErrorHandle = ^uintptr(11) // STD_ERROR_HANDLE = -12

// redirectStderr points the process's standard error handle (what children
// and the runtime write to) and os.Stderr at f. Unlike a descriptor on Unix,
// os.Stderr holds its own copy of the handle, so it is replaced as well; a
// goroutine reading os.Stderr at that very moment may still see the old one.
func redirectStderr(f *os.File) (func(), error) {
	old := os.Stderr
	prev, err := syscall.GetStdHandle(syscall.STD_ERROR_HANDLE)
	if err != nil {
		return nil, err
	}
	if r, _, e := setStdHandle.Call(stdErrorHandle, f.Fd()); r == 0 {
		return nil, e
	}
	os.Stderr = f
	return func() {
		setStdHandle.Call(stdErrorHandle, uintptr(prev))
		os.Stderr = old
	}, nil
}
