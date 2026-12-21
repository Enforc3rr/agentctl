//go:build windows

package safefs

import "errors"

func mkfifo(string) error { return errors.New("no fifo") }
