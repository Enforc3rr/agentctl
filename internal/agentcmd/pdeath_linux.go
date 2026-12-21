package agentcmd

import (
	"os/exec"
	"syscall"
)

// dieWithParent asks the kernel to kill the command if the server is killed
// (SIGKILL cannot be caught, so nothing else could do it). The signal is tied
// to the OS thread that started the command: Runner.exec locks its goroutine
// to that thread until the command ends.
func dieWithParent(cmd *exec.Cmd) {
	if cmd.SysProcAttr != nil {
		cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
	}
}
