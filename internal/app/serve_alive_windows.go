//go:build windows

package app

import "os"

func pidAlive(pid int) bool {
	p, err := os.FindProcess(pid) // opens a handle: fails if the process is gone
	if err != nil {
		return false
	}
	p.Release()
	return true
}
