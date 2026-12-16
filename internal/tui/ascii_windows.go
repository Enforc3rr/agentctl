//go:build windows

package tui

import "syscall"

// osLacksUnicode reports a Windows console whose output code page is not
// UTF-8 (65001): box and block glyphs would show as `?` or boxes there. When
// there is no console (output redirected) the call fails and Unicode stays on.
func osLacksUnicode() bool {
	r, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleOutputCP").Call()
	return r != 0 && r != 65001
}
