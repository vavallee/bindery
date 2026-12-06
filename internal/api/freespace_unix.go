//go:build !windows

package api

import (
	"math"
	"syscall"
)

func statFreeSpace(path string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, err
	}
	if stat.Bsize <= 0 {
		return 0, nil
	}
	// Bavail is uint64, Bsize is int64. Multiply in float64 to avoid overflow;
	// cap to MaxInt64 — no real filesystem has more than 9 EB free.
	free := float64(stat.Bavail) * float64(stat.Bsize)
	if free > math.MaxInt64 {
		return math.MaxInt64, nil
	}
	return int64(free), nil
}

// statDiskUsage is statFreeSpace plus the filesystem's total size, for the
// dashboard health list's percentage thresholds. supported is true here; the
// Windows sibling reports false so a caller never mistakes "cannot measure"
// for "full".
func statDiskUsage(path string) (free, total int64, supported bool, err error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, 0, true, err
	}
	if stat.Bsize <= 0 {
		return 0, 0, false, nil
	}
	clamp := func(v float64) int64 {
		if v > math.MaxInt64 {
			return math.MaxInt64
		}
		return int64(v)
	}
	return clamp(float64(stat.Bavail) * float64(stat.Bsize)), clamp(float64(stat.Blocks) * float64(stat.Bsize)), true, nil
}
