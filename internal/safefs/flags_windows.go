//go:build windows

package safefs

// Windows has no FIFOs; the open handle is still checked to be a regular file,
// and os.Root refuses links that lead out of the folder.
const (
	readFlags   = 0
	createFlags = 0
	appendFlags = 0
)
