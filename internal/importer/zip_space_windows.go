//go:build windows

package importer

// zipFreeSpace cannot measure free space here; the size caps still bound a ZIP.
func zipFreeSpace(string) (int64, bool) { return 0, false }
