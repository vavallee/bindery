//go:build !windows

package importer

import (
	"math"
	"syscall"
)

// zipFreeSpace reports the bytes available to an unprivileged writer on the
// filesystem holding path. ok is false when it cannot be measured.
func zipFreeSpace(path string) (int64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil || st.Bsize <= 0 {
		return 0, false
	}
	free := float64(st.Bavail) * float64(st.Bsize)
	if free > math.MaxInt64 {
		return math.MaxInt64, true
	}
	return int64(free), true
}
