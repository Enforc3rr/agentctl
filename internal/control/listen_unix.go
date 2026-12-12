//go:build !windows

package control

import (
	"errors"
	"net"
	"os"
	"syscall"
)

func listenPrivate(path string) (net.Listener, error) {
	old := syscall.Umask(0o177)
	defer syscall.Umask(old)
	return net.Listen("unix", path)
}

func isSocket(fi os.FileInfo) bool { return fi.Mode()&os.ModeSocket != 0 }

// staleDialErr reports a dial error that proves nobody listens on the socket.
func staleDialErr(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT)
}
