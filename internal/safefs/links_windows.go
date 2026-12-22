//go:build windows

package safefs

import "os"

// Windows: the link count and owner are not available through os.FileInfo.
func linkInfo(os.FileInfo) (uint64, uint32, bool) { return 0, 0, false }
