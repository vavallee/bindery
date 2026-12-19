//go:build !darwin

package db

// platformStatFilesystem reports nothing off macOS: the AFP locking style
// exists only in SQLite's macOS build.
func platformStatFilesystem(string) (fsType string, readOnly bool, err error) {
	return "", false, nil
}
