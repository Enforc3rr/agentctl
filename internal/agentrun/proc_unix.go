//go:build !windows

package agentrun

import (
	"os/exec"
	"syscall"
)

// ownGroup puts the child in its own process group and makes cancelling kill
// that whole group, so the tools the CLI started die with it. The supervisor
// does this itself (it does not depend on how `agent stop` signals).
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
