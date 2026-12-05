package importer

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/vavallee/bindery/internal/dirperm"
)

// HardlinkFile creates a hard link at dst pointing to the same inode as src.
// When the two paths turn out to be on different mounts (EXDEV — common with
// separate Docker bind mounts or Unraid /mnt/user shares that share a device id
// but not a mount), it falls back to a COPY. A copy is seeding-safe: src is
// left in place, so the download client keeps seeding — unlike a move fallback,
// which would break seeding. The cost is extra disk for the imported copy.
// Non-EXDEV errors (permissions, missing source) are returned as-is.
func HardlinkFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), dirperm.Library()); err != nil {
		return fmt.Errorf("create dir: %w", err)
	}
	if err := osLink(src, dst); err != nil {
		if crossDeviceErr(err) {
			return copyFile(src, dst)
		}
		return linkError(src, dst, err)
	}
	return nil
}

// linkError wraps an os.Link failure with guidance that matches its cause.
//
// Every non-EXDEV link failure used to be reported as "download dir and
// library must be on the same filesystem", which is only ever a guess and was
// actively wrong for the case that reported it (#2275): a destination
// collision on a single ZFS dataset, where the advice sent the user to check
// mounts that had nothing to do with it.
//
// The mount hint survives as the default arm rather than being dropped
// outright, because crossDeviceErr only recognises syscall.EXDEV — on Windows
// (and in the non-Unix build, where it always returns false) a genuine
// cross-volume link failure arrives here unlabelled, and there the hint is the
// right guess. The three causes below are the ones that are knowable, so they
// no longer get the guess.
func linkError(src, dst string, err error) error {
	switch {
	case errors.Is(err, fs.ErrExist):
		return fmt.Errorf("hardlink %q → %q: %w (a file is already at the destination)", src, dst, err)
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("hardlink %q → %q: %w (the source file is missing)", src, dst, err)
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("hardlink %q → %q: %w (check the permissions on the download dir and the library)", src, dst, err)
	default:
		return fmt.Errorf("hardlink %q → %q: %w (download dir and library must be on the same filesystem)", src, dst, err)
	}
}

// HardlinkDir mirrors a directory tree from src into dst by hard-linking every
// regular file. Directory entries are created normally. Both trees must be on
// the same filesystem — no fallback is attempted on cross-filesystem failure.
//
// Uses os.Root to scope traversal, preventing symlink-based TOCTOU (gosec G122).
func HardlinkDir(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("stat source dir: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("source is not a directory: %s", src)
	}
	if err := checkDestNotInsideSource("hardlink", src, dst); err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("destination already exists: %s", dst)
	}
	if err := os.MkdirAll(dst, dirperm.Library()); err != nil {
		return fmt.Errorf("create dest dir: %w", err)
	}

	srcRoot, err := os.OpenRoot(src)
	if err != nil {
		return fmt.Errorf("open source root: %w", err)
	}
	defer func() { _ = srcRoot.Close() }()

	dstRoot, err := os.OpenRoot(dst)
	if err != nil {
		return fmt.Errorf("open dest root: %w", err)
	}
	defer func() { _ = dstRoot.Close() }()

	if err := hardlinkDirRooted(srcRoot, dstRoot, "."); err != nil {
		_ = os.RemoveAll(dst)
		return err
	}
	return nil
}

// HardlinkDirMerge is HardlinkDir's merge-aware sibling — see
// CopyDirMergeCtx for the shared rationale and the same "only when the
// caller has already verified dst is this book's own folder" caveat. dst is
// created if absent and reused as-is if present; a same-named file already
// at the destination is skipped (not overwritten, not re-linked), and its
// relative path is returned.
func HardlinkDirMerge(src, dst string) (skipped []string, err error) {
	info, err := os.Stat(src)
	if err != nil {
		return nil, fmt.Errorf("stat source dir: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("source is not a directory: %s", src)
	}
	if err := checkDestNotInsideSource("hardlink", src, dst); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dst, dirperm.Library()); err != nil {
		return nil, fmt.Errorf("create dest dir: %w", err)
	}

	srcRoot, err := os.OpenRoot(src)
	if err != nil {
		return nil, fmt.Errorf("open source root: %w", err)
	}
	defer func() { _ = srcRoot.Close() }()

	dstRoot, err := os.OpenRoot(dst)
	if err != nil {
		return nil, fmt.Errorf("open dest root: %w", err)
	}
	defer func() { _ = dstRoot.Close() }()

	acc := &mergeSkipTracker{}
	if err := mergeHardlinkDirRooted(srcRoot, dstRoot, ".", acc); err != nil {
		return acc.skipped, err
	}
	return acc.skipped, nil
}

func mergeHardlinkDirRooted(srcRoot, dstRoot *os.Root, rel string, acc *mergeSkipTracker) error {
	f, err := srcRoot.Open(rel)
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, e := range entries {
		child := filepath.Join(rel, e.Name())
		if !e.Type().IsRegular() && !e.IsDir() {
			continue // skip symlinks
		}
		if e.Type().IsRegular() && isDownloadArtifact(e.Name()) {
			continue // receipts/repair files never enter the library (#1542)
		}
		if e.IsDir() {
			if err := dstRoot.Mkdir(child, dirperm.Library()); err != nil && !os.IsExist(err) {
				return err
			}
			if err := mergeHardlinkDirRooted(srcRoot, dstRoot, child, acc); err != nil {
				return err
			}
			continue
		}
		if _, statErr := dstRoot.Stat(child); statErr == nil {
			acc.skipped = append(acc.skipped, child)
			continue
		}
		srcPath := filepath.Join(srcRoot.Name(), child)
		dstPath := filepath.Join(dstRoot.Name(), child)
		if err := osLink(srcPath, dstPath); err != nil {
			if crossDeviceErr(err) {
				if cerr := copyFileRooted(srcRoot, dstRoot, child); cerr != nil {
					return fmt.Errorf("hardlink cross-device copy fallback %q → %q: %w", srcPath, dstPath, cerr)
				}
				continue
			}
			return linkError(srcPath, dstPath, err)
		}
	}
	return nil
}

func hardlinkDirRooted(srcRoot, dstRoot *os.Root, rel string) error {
	f, err := srcRoot.Open(rel)
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, e := range entries {
		child := filepath.Join(rel, e.Name())
		if !e.Type().IsRegular() && !e.IsDir() {
			continue // skip symlinks
		}
		if e.Type().IsRegular() && isDownloadArtifact(e.Name()) {
			continue // receipts/repair files never enter the library (#1542)
		}
		if e.IsDir() {
			if err := dstRoot.Mkdir(child, dirperm.Library()); err != nil && !os.IsExist(err) {
				return err
			}
			if err := hardlinkDirRooted(srcRoot, dstRoot, child); err != nil {
				return err
			}
			continue
		}
		srcPath := filepath.Join(srcRoot.Name(), child)
		dstPath := filepath.Join(dstRoot.Name(), child)
		if err := osLink(srcPath, dstPath); err != nil {
			// Cross-mount (EXDEV): fall back to a seeding-safe rooted copy for
			// this entry instead of failing the whole audiobook folder. See
			// HardlinkFile for the copy-vs-move rationale.
			if crossDeviceErr(err) {
				if cerr := copyFileRooted(srcRoot, dstRoot, child); cerr != nil {
					return fmt.Errorf("hardlink cross-device copy fallback %q → %q: %w", srcPath, dstPath, cerr)
				}
				continue
			}
			return linkError(srcPath, dstPath, err)
		}
	}
	return nil
}

// osLink is an indirection seam over os.Link so tests can simulate a
// cross-device (EXDEV) link failure and exercise the seeding-safe copy
// fallback without a second real filesystem. Production always uses os.Link.
var osLink = os.Link
