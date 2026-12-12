package control

import (
	"errors"
	"net"
	"os"
	"syscall"
)

func listenPrivate(path string) (net.Listener, error) { return net.Listen("unix", path) }

// isSocket: AF_UNIX sockets are reparse points on Windows and Go does not
// report ModeSocket for them, so refuse only plain files and folders.
func isSocket(fi os.FileInfo) bool { return !fi.Mode().IsRegular() && !fi.IsDir() }

const wsaeconnrefused = syscall.Errno(10061)

func staleDialErr(err error) bool {
	return errors.Is(err, wsaeconnrefused) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, os.ErrNotExist)
}
