package agentrun

import "syscall"

const (
	prGetDumpable = 3
	prSetDumpable = 4
)

// HardenProcess makes the process non-dumpable (prctl PR_SET_DUMPABLE 0), so
// tools running as the same uid cannot read its memory or environment through
// /proc/PID. Best effort; children are unaffected (execve resets the flag).
func HardenProcess() error {
	if _, _, e := syscall.Syscall(syscall.SYS_PRCTL, prSetDumpable, 0, 0); e != 0 {
		return e
	}
	return nil
}

// Dumpable reports the PR_GET_DUMPABLE flag (1 dumpable, 0 not, -1 unknown).
func Dumpable() int {
	r, _, e := syscall.Syscall(syscall.SYS_PRCTL, prGetDumpable, 0, 0)
	if e != 0 {
		return -1
	}
	return int(r)
}
