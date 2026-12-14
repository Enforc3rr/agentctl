//go:build windows

package workspace

import (
	"errors"
	"os"
	"syscall"
	"time"
	"unsafe"
)

// lockFile uses an exclusive-create lock file on Windows.
func lockFile(path string) (func(), error) {
	deadline := time.Now().Add(30 * time.Second)
	for {
		f, err := os.OpenFile(path+".excl", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err == nil {
			f.Close()
			return func() { os.Remove(path + ".excl") }, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("timed out waiting for workspace lock " + path + ".excl")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

var (
	kernel32     = syscall.NewLazyDLL("kernel32.dll")
	procLockFile = kernel32.NewProc("LockFileEx")
)

const (
	lockfileFailImmediately = 0x1
	lockfileExclusive       = 0x2
)

// tryLockFile takes an exclusive byte-range lock (LockFileEx) on the file
// without waiting; ok is false if another process holds it. Unlike the
// exclusive-create file above, the system drops this lock when the process
// dies, so a crash never leaves a stale lock behind.
func tryLockFile(path string) (func(), bool, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	var ol syscall.Overlapped
	r, _, errno := procLockFile.Call(f.Fd(), lockfileExclusive|lockfileFailImmediately, 0, 1, 0, uintptr(unsafe.Pointer(&ol)))
	if r == 0 {
		f.Close()
		const errLockViolation = syscall.Errno(33) // ERROR_LOCK_VIOLATION
		if errno == errLockViolation {
			return nil, false, nil
		}
		return nil, false, errno
	}
	return func() { f.Close() }, true, nil // closing the file releases the lock
}
