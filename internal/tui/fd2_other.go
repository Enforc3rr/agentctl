//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !windows

package tui

import "os"

// redirectStderr swaps os.Stderr only (no descriptor redirection here).
func redirectStderr(f *os.File) (func(), error) {
	old := os.Stderr
	os.Stderr = f
	return func() { os.Stderr = old }, nil
}
