//go:build darwin

package db

import "syscall"

// mntRDOnly is MNT_RDONLY from <sys/mount.h>. Package syscall does not export
// it for macOS; SQLite's generated code uses the same value.
const mntRDOnly = 0x1

// platformStatFilesystem asks statfs(2) for the filesystem type name and the
// read-only mount flag, the same two facts SQLite's _autolockIoFinderImpl
// reads before it picks a locking style.
func platformStatFilesystem(path string) (fsType string, readOnly bool, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return "", false, err
	}
	name := make([]byte, 0, len(st.Fstypename))
	for _, c := range st.Fstypename {
		if c == 0 {
			break
		}
		name = append(name, byte(c))
	}
	return string(name), st.Flags&mntRDOnly != 0, nil
}
