//go:build windows

package backup

// freeSpace cannot measure free space here; a copy that does not fit fails and
// its partial file is removed.
func freeSpace(string) (int64, bool) { return 0, false }
