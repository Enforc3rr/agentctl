//go:build windows

package transcript

import "errors"

func mkfifo(string) error { return errors.New("no fifo") }
