//go:build linux

package runtime

import (
	"fmt"
	"os"
	"strings"
)

// procStart returns the process start time in clock ticks since boot.
func procStart(pid int) string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ""
	}
	s := string(b)
	i := strings.LastIndex(s, ")")
	if i < 0 {
		return ""
	}
	f := strings.Fields(s[i+1:])
	// Fields after the command: state is f[0]; starttime is field 22 overall, f[19].
	if len(f) < 20 {
		return ""
	}
	return f[19]
}
