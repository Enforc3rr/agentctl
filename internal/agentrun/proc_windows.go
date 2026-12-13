//go:build windows

package agentrun

import (
	"os/exec"
	"strconv"
)

// ownGroup makes cancelling kill the child's whole process tree.
func ownGroup(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run(); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}
