package db

import (
	"fmt"
	"os"
	"path/filepath"
)

// afpLockFilesystems are the filesystem type names for which SQLite's unix
// VFS on macOS picks its AFP locking style. The set is read from the autolock
// table of the SQLite build this binary embeds (modernc.org/sqlite v1.64.0,
// lib/sqlite_g_0000000000000003.go, _aMap near line 10826 and
// _autolockIoFinderImpl near line 13802): "hfs" and "ufs" lock with POSIX
// fcntl, "webdav" does not lock, and "afpfs" and "smbfs" lock through
// fsctl(2). A volume mounted read-only gets no locking at all, whatever its
// type.
//
// The AFP style is the problem (#4515). modernc.org/libc v1.80.1, the version
// modernc.org/sqlite v1.64.0 is generated against, has no fsctl: Xfsctl in
// libc_darwin.go panics. The panic is raised while SQLite holds the mutex of
// the file's inode entry, so it cannot be recovered into an error: the next
// close of any connection to that file would block on the mutex forever while
// holding the global mutex of the unix VFS. So the lock must never be
// attempted. Callers either refuse the path (RejectAFPLockFilesystem) or open
// it with immutable=1, which takes no locks at all.
//
// Remove all of this once Bindery runs a modernc.org/sqlite release generated
// against a libc with a working Xfsctl (libc v1.83.2 has one).
var afpLockFilesystems = map[string]bool{
	"afpfs": true,
	"smbfs": true,
}

// statFilesystem reports the type name of the filesystem holding path and
// whether that filesystem is mounted read-only. It is the build tagged
// platform probe (statfs on macOS, a stub that reports nothing elsewhere) and
// a variable so tests can stand in for a macOS network mount on any platform.
var statFilesystem = platformStatFilesystem

// StubFilesystemForTest makes AFPLockFilesystem see every path as sitting on
// a filesystem of the given type until the returned function is called. It
// exists so packages that open SQLite files can test their handling of a
// macOS SMB or AFP volume on any platform. Not for production code.
func StubFilesystemForTest(fsType string, readOnlyMount bool) (restore func()) {
	prev := statFilesystem
	statFilesystem = func(string) (string, bool, error) { return fsType, readOnlyMount, nil }
	return func() { statFilesystem = prev }
}

// usesAFPLocking mirrors _autolockIoFinderImpl for the one outcome that
// matters here: whether SQLite would pick the AFP locking style.
func usesAFPLocking(fsType string, readOnlyMount bool) bool {
	return !readOnlyMount && afpLockFilesystems[fsType]
}

// AFPLockFilesystem returns the filesystem type name ("smbfs" or "afpfs") when
// a SQLite database at path would be locked with the AFP style, which this
// build cannot do (see afpLockFilesystems), and "" otherwise. It is always ""
// off macOS. path may name a file that does not exist yet; the directory that
// will hold it is asked instead. A path that cannot be examined reports "",
// so the normal open runs and reports its own error.
func AFPLockFilesystem(path string) string {
	if !IsReopenablePath(path) {
		return ""
	}
	target := path
	if _, err := os.Stat(target); err != nil {
		target = filepath.Dir(target)
	}
	fsType, readOnly, err := statFilesystem(target)
	if err != nil || !usesAFPLocking(fsType, readOnly) {
		return ""
	}
	return fsType
}

// RejectAFPLockFilesystem returns an error when opening the SQLite file at
// path for locked access would end the process (see afpLockFilesystems). what
// names the file's role for the message, for example "database".
func RejectAFPLockFilesystem(what, path string) error {
	fsType := AFPLockFilesystem(path)
	if fsType == "" {
		return nil
	}
	return fmt.Errorf("%s %q is on a %s network volume: on macOS this build of Bindery cannot take SQLite's locks on SMB or AFP volumes and would exit at the first one (#4515). Keep it on a local disk",
		what, path, fsType)
}
