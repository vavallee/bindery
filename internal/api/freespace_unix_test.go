//go:build !windows

package api

import "testing"

// TestStatDiskUsage_RealFilesystem measures a temp dir and refuses a missing
// path, so the health list's free space source is exercised for real.
func TestStatDiskUsage_RealFilesystem(t *testing.T) {
	free, total, supported, err := statDiskUsage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !supported || total <= 0 || free < 0 || free > total {
		t.Errorf("free %d, total %d, supported %v: want a measured filesystem with free within total", free, total, supported)
	}
	if _, _, _, err := statDiskUsage(t.TempDir() + "/missing"); err == nil {
		t.Error("a missing path measured without error")
	}
	if free, err := statFreeSpace(t.TempDir()); err != nil || free < 0 {
		t.Errorf("statFreeSpace = %d, %v", free, err)
	}
	if _, err := statFreeSpace(t.TempDir() + "/missing"); err == nil {
		t.Error("statFreeSpace on a missing path returned no error")
	}
}
