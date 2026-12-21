//go:build !linux && !windows

package agentcmd

import "os/exec"

// dieWithParent does nothing here: only Linux has a parent-death signal. A
// SIGKILLed server can leave its one running command to finish on its own.
func dieWithParent(*exec.Cmd) {}
