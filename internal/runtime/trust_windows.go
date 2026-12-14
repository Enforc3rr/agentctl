package runtime

import "os"

// trustedPath only checks that the path exists (Windows has no uid or mode bits to check).
func trustedPath(path string) error {
	_, err := os.Lstat(path)
	return err
}
