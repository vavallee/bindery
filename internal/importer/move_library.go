package importer

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/vavallee/bindery/internal/dirperm"
)

// moveLibraryDir moves a folder that is already in the library (Rename files,
// MoveDirCtx). Unlike moveDir, which prepares a download for the library, it
// treats everything in the folder as the user's:
//
//   - the rename fast path does not sweep receipt and repair files
//     (.nzb, .par2, .sfv, ...) out of the moved folder;
//   - the copy route used across filesystems copies every regular file,
//     recreates symlinks with the target they had, and refuses the whole move
//     when it meets anything it cannot reproduce (a device, pipe or socket);
//   - the source is removed only after every entry has been checked at the
//     destination, and a failed copy removes the destination it created and
//     leaves the source as it was.
//
// dst must not exist. allowRename=false forces the copy route, which is what
// a rename across filesystems (EXDEV) falls through to.
func moveLibraryDir(ctx context.Context, src, dst string, allowRename bool) error {
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("stat source dir: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("source is not a directory: %s", src)
	}
	if err := checkDestNotInsideSource("move", src, dst); err != nil {
		return err
	}
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("destination already exists: %s", dst)
	}
	if err := os.MkdirAll(filepath.Dir(dst), dirperm.Library()); err != nil {
		return fmt.Errorf("create parent dir: %w", err)
	}
	if allowRename {
		if err := os.Rename(src, dst); err == nil {
			return nil
		}
	}
	if err := copyTreeVerbatim(ctx, src, dst); err != nil {
		_ = os.RemoveAll(dst)
		return fmt.Errorf("copy dir: %w", err)
	}
	if err := verifyTreeCopied(src, dst); err != nil {
		_ = os.RemoveAll(dst)
		return fmt.Errorf("verify copied dir: %w", err)
	}
	if err := os.RemoveAll(src); err != nil {
		return sourceNotRemoved(err)
	}
	return nil
}

// copyTreeVerbatim copies src to dst entry by entry without following links:
// directories are created, regular files are copied, symlinks are recreated
// with the target text they had. Any other entry (device, pipe, socket) is an
// error, so the caller keeps the source.
func copyTreeVerbatim(ctx context.Context, src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(target, dirperm.Library())
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case d.Type().IsRegular():
			return copyFileExclusiveCtx(ctx, path, target)
		default:
			return fmt.Errorf("%s is not a regular file, directory or symlink and cannot be copied", path)
		}
	})
}

// verifyTreeCopied checks that every entry under src exists under dst with the
// same kind, and for a regular file the same size, for a symlink the same
// target. It is the check that makes removing src safe.
func verifyTreeCopied(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		got, err := os.Lstat(filepath.Join(dst, rel))
		if err != nil {
			return fmt.Errorf("%s is missing at the destination: %w", rel, err)
		}
		want, err := d.Info()
		if err != nil {
			return err
		}
		if want.Mode().Type() != got.Mode().Type() {
			return fmt.Errorf("%s changed kind at the destination", rel)
		}
		switch {
		case want.Mode().IsRegular():
			if want.Size() != got.Size() {
				return fmt.Errorf("%s has size %d at the destination, want %d", rel, got.Size(), want.Size())
			}
		case want.Mode()&fs.ModeSymlink != 0:
			a, aerr := os.Readlink(path)
			b, berr := os.Readlink(filepath.Join(dst, rel))
			if aerr != nil || berr != nil || a != b {
				return fmt.Errorf("%s has a different link target at the destination", rel)
			}
		}
		return nil
	})
}
