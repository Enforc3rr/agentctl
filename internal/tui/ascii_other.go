//go:build !windows

package tui

// osLacksUnicode is false off Windows: terminals there are trusted with UTF-8.
func osLacksUnicode() bool { return false }
