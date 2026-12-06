package importer

import (
	"os"
	"syscall"
	"time"
)

// fileChangeTime is when the file at path last arrived or changed where it is.
// The modification time cannot say that: a copy that keeps timestamps, a move
// and a hardlink all carry the download's own mtime into the library. The inode
// change time is set by a create, a rename and a link.
func fileChangeTime(path string) (time.Time, bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return time.Time{}, false
	}
	return time.Unix(st.Ctim.Unix()), true
}
