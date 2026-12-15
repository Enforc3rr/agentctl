//go:build windows

package control

import "os"

// ownedByMe: Windows ACLs are not inspected (see docs/remote-agents.md).
func ownedByMe(os.FileInfo) bool { return true }
