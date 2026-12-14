//go:build !linux

package app

// procStart is only known on Linux; elsewhere a pid is checked for life only.
func procStart(int) string { return "" }
