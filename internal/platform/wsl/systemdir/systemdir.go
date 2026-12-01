// Package systemdir locates the Windows system directory projected into WSL.
package systemdir

import (
	"errors"
	"os"
)

// Path uses the root-owned link provisioned by the native installer. The
// conventional path also supports distributions installed before this link.
func Path() string {
	const recorded = "/etc/hacocoon/windows-system32"
	if _, err := os.Lstat(recorded); !errors.Is(err, os.ErrNotExist) {
		return recorded
	}
	return "/mnt/c/Windows/System32"
}
