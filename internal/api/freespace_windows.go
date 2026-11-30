//go:build windows

package api

func statFreeSpace(_ string) (int64, error) {
	return 0, nil
}

// statDiskUsage cannot measure on Windows, the same as statFreeSpace. It says
// so with supported=false, so the health list skips the space thresholds
// rather than reading 0 bytes free as a full disk.
func statDiskUsage(_ string) (free, total int64, supported bool, err error) {
	return 0, 0, false, nil
}
