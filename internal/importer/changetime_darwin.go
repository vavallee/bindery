package importer

import (
	"os"
	"syscall"
	"time"
)

// fileChangeTime is the inode change time; see changetime_linux.go.
func fileChangeTime(path string) (time.Time, bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return time.Time{}, false
	}
	return time.Unix(st.Ctimespec.Unix()), true
}
