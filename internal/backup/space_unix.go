//go:build !windows

package backup

import (
	"math"
	"syscall"
)

// freeSpace reports the bytes available to an unprivileged writer under dir.
func freeSpace(dir string) (int64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil || st.Bsize <= 0 {
		return 0, false
	}
	return int64(min(float64(st.Bavail)*float64(st.Bsize), float64(math.MaxInt64/2))), true
}
