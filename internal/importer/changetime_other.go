//go:build !linux && !darwin

package importer

import (
	"os"
	"time"
)

// fileChangeTime falls back to the modification time where there is no inode
// change time. A file that kept an older mtime then reads as older than the hand
// off, which leaves the download in the queue: the safe direction.
func fileChangeTime(path string) (time.Time, bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}
