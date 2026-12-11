//go:build windows

package runtime

import (
	"os"
	"os/exec"
	"strconv"
)

func detach(*exec.Cmd) {}

func alive(pid int) bool {
	out, err := exec.Command("tasklist", "/FI", "PID eq "+strconv.Itoa(pid), "/NH").Output()
	return err == nil && len(out) > 0 && !containsNoTasks(string(out))
}

func containsNoTasks(s string) bool { return len(s) < 10 || s[:4] == "INFO" }

func terminate(pid int, _ bool) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}
func kill(pid int, _ bool) error { return terminate(pid, false) }

func groupAlive(int) bool { return false }
