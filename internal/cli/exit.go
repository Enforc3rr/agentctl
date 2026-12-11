package cli

import (
	"errors"
	"fmt"
	"os"
)

// ExitError makes the process exit with Code. When Msg is empty the command
// has already printed everything the user needs, so Execute prints nothing.
type ExitError struct {
	Code int
	Msg  string
}

func (e *ExitError) Error() string {
	if e.Msg != "" {
		return e.Msg
	}
	return fmt.Sprintf("exit status %d", e.Code)
}

// exitCode prints err (unless it is a silent ExitError) and returns the exit code.
func exitCode(err error) int {
	var ee *ExitError
	if errors.As(err, &ee) {
		if ee.Msg != "" {
			fmt.Fprintln(os.Stderr, "error:", ee.Msg)
		}
		return ee.Code
	}
	fmt.Fprintln(os.Stderr, "error:", err)
	return 1
}
