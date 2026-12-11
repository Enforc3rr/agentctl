//go:build !linux

package runtime

func procStart(int) string { return "" }
