//go:build windows

package workspace

import (
	"errors"
	"os"
	"time"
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
