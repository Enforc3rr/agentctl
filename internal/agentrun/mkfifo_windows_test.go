//go:build windows

package agentrun

import "errors"

func syscallMkfifo(string) error { return errors.New("no fifo on windows") }
