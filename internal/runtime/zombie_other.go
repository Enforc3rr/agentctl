//go:build !linux && !windows

package runtime

func isZombie(int) bool { return false }
