package importer

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/vavallee/bindery/internal/dirperm"
)

// copyDirPublicCtx is the implementation behind CopyDirCtx. On
// cancellation the partial destination is removed; the source is never
// touched (copy mode preserves seeding).
func copyDirPublicCtx(ctx context.Context, src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("stat source dir: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("source is not a directory: %s", src)
	}
	if err := checkDestNotInsideSource("copy", src, dst); err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("destination already exists: %s", dst)
	}
	if err := os.MkdirAll(filepath.Dir(dst), dirperm.Library()); err != nil {
		return fmt.Errorf("create parent dir: %w", err)
	}
	if err := copyDirContext(ctx, src, dst); err != nil {
		_ = os.RemoveAll(dst)
		return fmt.Errorf("copy dir: %w", err)
	}
	return nil
}

// CopyDirMergeCtx is CopyDirCtx's merge-aware sibling: instead of refusing
// when dst already exists, it merges src's contents into it, skipping (never
// overwriting) any file that already exists at the corresponding destination
// path, and returns the relative paths of any skipped files.
//
// Only call this when the caller has already verified dst is legitimately
// this same book's own folder via its other format (the shared-folder
// layout, #1959) — not for the general "destination already exists" case,
// which stays a hard refusal via CopyDirCtx everywhere else. A skip is a
// silent-by-filesystem-standards event, so the caller is expected to surface
// the returned list (History/notifications) rather than let it disappear.
//
// NOTE for future edits: unlike CopyDirCtx/HardlinkDir/moveDirCtx, none of
// the *Merge functions roll back by removing dst on error, and they must
// not be "tidied up" to match their siblings. Those siblings own the
// destination they created, so wiping it is safe; a merge destination is
// pre-existing and holds the book's other format, so an os.RemoveAll(dst)
// here would delete a file the user already had. The cost is that a failed
// or cancelled merge can leave partially-placed files in dst — accepted
// deliberately, and self-correcting: a retry re-runs the merge and skips
// whatever already landed.
func CopyDirMergeCtx(ctx context.Context, src, dst string) (skipped []string, err error) {
	info, err := os.Stat(src)
	if err != nil {
		return nil, fmt.Errorf("stat source dir: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("source is not a directory: %s", src)
	}
	if err := checkDestNotInsideSource("copy", src, dst); err != nil {
		return nil, err
	}
	return mergeCopyDirContext(ctx, src, dst)
}

// mergeCopyDirContext is copyDirContext's merge-aware sibling — see
// CopyDirMergeCtx. dst is created if absent and reused as-is if present.
func mergeCopyDirContext(ctx context.Context, srcDir, dstDir string) (skipped []string, err error) {
	return mergeCopyDirFiltered(ctx, srcDir, dstDir, isDownloadArtifact)
}

// mergeCopyDirFiltered is mergeCopyDirContext with the left-behind set chosen
// by the caller, as copyDirFiltered is for copyDirContext.
func mergeCopyDirFiltered(ctx context.Context, srcDir, dstDir string, skip func(string) bool) (skipped []string, err error) {
	if dirContains(srcDir, dstDir) {
		return nil, fmt.Errorf("%w: %s is inside %s", ErrDestInsideSource, dstDir, srcDir)
	}
	if err := os.MkdirAll(dstDir, dirperm.Library()); err != nil {
		return nil, err
	}
	srcRoot, err := os.OpenRoot(srcDir)
	if err != nil {
		return nil, fmt.Errorf("open source root: %w", err)
	}
	defer func() { _ = srcRoot.Close() }()

	dstRoot, err := os.OpenRoot(dstDir)
	if err != nil {
		return nil, fmt.Errorf("open dest root: %w", err)
	}
	defer func() { _ = dstRoot.Close() }()

	acc := &mergeSkipTracker{}
	if err := mergeCopyDirRooted(ctx, srcRoot, dstRoot, ".", acc, skip); err != nil {
		return acc.skipped, err
	}
	return acc.skipped, nil
}

// mergeSkipTracker accumulates the relative paths of files a merge walk
// declined to overwrite because a same-named file already existed at the
// destination (e.g. both an ebook and audiobook folder independently
// carrying their own cover.jpg).
type mergeSkipTracker struct {
	skipped []string
}

func mergeCopyDirRooted(ctx context.Context, srcRoot, dstRoot *os.Root, rel string, acc *mergeSkipTracker, skip func(string) bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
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
		if err := ctx.Err(); err != nil {
			return err
		}
		child := filepath.Join(rel, e.Name())
		if !e.Type().IsRegular() && !e.IsDir() {
			continue // skip symlinks and other non-regular entries
		}
		if e.Type().IsRegular() && skip(e.Name()) {
			continue // receipts/repair files never enter the library (#1542)
		}
		if e.IsDir() {
			if err := dstRoot.Mkdir(child, dirperm.Library()); err != nil && !os.IsExist(err) {
				return err
			}
			if err := mergeCopyDirRooted(ctx, srcRoot, dstRoot, child, acc, skip); err != nil {
				return err
			}
			continue
		}
		if _, statErr := dstRoot.Stat(child); statErr == nil {
			acc.skipped = append(acc.skipped, child)
			continue
		}
		if err := copyFileRooted(srcRoot, dstRoot, child); err != nil {
			return err
		}
	}
	return nil
}

// copyDirContext recursively copies srcDir contents into dstDir, preserving the
// internal layout. dstDir will be created (including parents).
//
// Uses os.Root to scope all filesystem operations, preventing symlink-based
// TOCTOU traversal (gosec G122). A symlink inside the source tree that
// points outside the root is rejected by the kernel, not by user-space
// checks that can race.
//
// ctx is checked before every directory entry and before every file copy, so a
// cancelled import (30-min cap or shutdown) stops the copy promptly and returns
// ctx.Err() instead of running to completion in a detached goroutine. This is
// what lets callers safely skip os.RemoveAll(src) on cancellation — the copy
// never finishes, so the seeding source is never deleted.
func copyDirContext(ctx context.Context, srcDir, dstDir string) error {
	return copyDirFiltered(ctx, srcDir, dstDir, isDownloadArtifact)
}

// copyDirFiltered is copyDirContext with the set of files left behind chosen
// by the caller. Copy mode passes isDownloadArtifact, which keeps archive
// volumes out of the library. A move passes isReceiptOrRepairFile: the move
// deletes the source afterwards, so leaving a volume behind would destroy it.
func copyDirFiltered(ctx context.Context, srcDir, dstDir string, skip func(string) bool) error {
	// A destination nested inside the source is unwalkable: the recursion below
	// would descend into the directory tree it is creating and copy forever
	// (#1809). Refuse before anything is created.
	if dirContains(srcDir, dstDir) {
		return fmt.Errorf("%w: %s is inside %s", ErrDestInsideSource, dstDir, srcDir)
	}
	if err := os.MkdirAll(dstDir, dirperm.Library()); err != nil {
		return err
	}
	srcRoot, err := os.OpenRoot(srcDir)
	if err != nil {
		return fmt.Errorf("open source root: %w", err)
	}
	defer func() { _ = srcRoot.Close() }()

	dstRoot, err := os.OpenRoot(dstDir)
	if err != nil {
		return fmt.Errorf("open dest root: %w", err)
	}
	defer func() { _ = dstRoot.Close() }()

	return copyDirRooted(ctx, srcRoot, dstRoot, ".", skip)
}

func copyDirRooted(ctx context.Context, srcRoot, dstRoot *os.Root, rel string, skip func(string) bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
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
		if err := ctx.Err(); err != nil {
			return err
		}
		child := filepath.Join(rel, e.Name())
		if !e.Type().IsRegular() && !e.IsDir() {
			continue // skip symlinks and other non-regular entries
		}
		if e.Type().IsRegular() && skip(e.Name()) {
			continue // receipts/repair files never enter the library (#1542)
		}
		if e.IsDir() {
			if err := dstRoot.Mkdir(child, dirperm.Library()); err != nil && !os.IsExist(err) {
				return err
			}
			if err := copyDirRooted(ctx, srcRoot, dstRoot, child, skip); err != nil {
				return err
			}
			continue
		}
		if err := copyFileRooted(srcRoot, dstRoot, child); err != nil {
			return err
		}
	}
	return nil
}

func copyFileRooted(srcRoot, dstRoot *os.Root, rel string) error {
	in, err := srcRoot.Open(rel)
	if err != nil {
		return err
	}
	defer in.Close()

	// 0o666 is a request, not the result: the umask (or a parent default ACL)
	// decides, like copyToNewFileCtx. An explicit 0o644 collapses a default ACL
	// mask to r-- (#4213).
	out, err := dstRoot.OpenFile(rel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o666) // #nosec G302 -- same as os.Create, left to the umask
	if err != nil {
		return err
	}
	// closeOnce: explicit Close in the happy path surfaces deferred write
	// errors; the defer runs as a no-op safety net on early returns. Without
	// this, NFS write errors that the kernel does not surface until Close
	// would be swallowed and the importer would record a corrupt file as
	// successfully copied (Wave 4 / finding 24).
	closed := false
	defer func() {
		if !closed {
			_ = out.Close()
		}
	}()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return fmt.Errorf("sync: %w", err)
	}
	closed = true
	if err := out.Close(); err != nil {
		return fmt.Errorf("close: %w", err)
	}
	return nil
}

// copyFileCtx copies src to dst, returning ctx.Err() if the context is
// cancelled before the copy completes. Closing the file descriptors on
// cancellation encourages the blocking io.Copy goroutine to unblock on
// Linux (including NFS); if it does not, the goroutine exits when the
// process eventually closes those fds. Any partial dst is removed.
//
// out.Close() is invoked explicitly after Sync (Wave 4 / finding 24) so
// deferred write errors are surfaced. The kernel page cache can hold dirty
// pages from a successful Write call until close on NFS, where the actual
// server-side write happens; a swallowed Close error would record a
// successful copy of a corrupt file. The deferred Close runs only on the
// cancellation path, where the caller is already returning ctx.Err() and
// the Close error is meaningless.
func copyFileCtx(ctx context.Context, src, dst string) error {
	return copyFileModeCtx(ctx, src, dst, false)
}

// copyFileExclusiveCtx is copyFileCtx that never replaces anything: when dst
// already exists it fails with an error matching fs.ErrExist and dst is left
// as it was. The partial-file cleanup only ever removes a dst this call
// created.
func copyFileExclusiveCtx(ctx context.Context, src, dst string) error {
	return copyFileModeCtx(ctx, src, dst, true)
}

// copyFileModeCtx opens src for copyFileCtx and copyFileExclusiveCtx, then
// creates dst: truncating whatever is there, or with O_EXCL when exclusive.
//
// The source is opened without following a symlink at its last component and
// must be a regular file on the open handle. Callers that take a path from a
// download also confine it to the download root (sourceWithinRoot), which this
// function cannot know.
func copyFileModeCtx(ctx context.Context, src, dst string, exclusive bool) error {
	if err := refuseLinkSource(src); err != nil {
		return err
	}
	in, err := os.OpenFile(src, os.O_RDONLY|noFollowFlag, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := requireRegularFile(in, src); err != nil {
		return err
	}

	if exclusive {
		return copyToNewFileCtx(ctx, in, dst)
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	return copyOpenedCtx(ctx, in, out, dst)
}

// copyToNewFileCtx copies in to dst, which it creates exclusively, so an
// existing dst fails with an error matching fs.ErrExist and is left alone.
func copyToNewFileCtx(ctx context.Context, in *os.File, dst string) error {
	out, err := os.OpenFile(dst, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o666) // #nosec G302 -- the mode os.Create uses, left to the umask like every library file
	if err != nil {
		return err
	}
	return copyOpenedCtx(ctx, in, out, dst)
}

// copyOpenedCtx is the body of copyFileCtx and copyFileExclusiveCtx once both
// files are open: it copies in to out (a file just created at dst), syncs and
// closes out, and removes dst on failure or cancellation. It owns out.
func copyOpenedCtx(ctx context.Context, in, out *os.File, dst string) error {
	// closeOnce flag so the cancellation defer and the happy-path Close do
	// not double-close the same fd.
	closed := false
	defer func() {
		if !closed {
			_ = out.Close()
		}
	}()

	type result struct{ err error }
	ch := make(chan result, 1)
	go func() {
		_, copyErr := io.Copy(out, in)
		if copyErr == nil {
			copyErr = out.Sync()
		}
		ch <- result{copyErr}
	}()

	select {
	case r := <-ch:
		if r.err != nil {
			_ = os.Remove(dst)
			return r.err
		}
		// Close explicitly so NFS / FUSE filesystems that defer write
		// errors until Close surface them as a copy failure, not as a
		// silent partial file (finding 24). If Close fails, treat the
		// dst as corrupt and remove it so a retry sees a clean slate.
		closed = true
		if err := out.Close(); err != nil {
			_ = os.Remove(dst)
			return fmt.Errorf("close: %w", err)
		}
		return nil
	case <-ctx.Done():
		_ = in.Close()
		_ = out.Close()
		closed = true
		_ = os.Remove(dst)
		return ctx.Err()
	}
}

func copyFile(src, dst string) error {
	return copyFileCtx(context.Background(), src, dst)
}
