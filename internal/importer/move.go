package importer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/vavallee/bindery/internal/dirperm"
)

// moveDirCtx is the implementation behind MoveDirCtx, the library-internal
// move. See moveLibraryDir: it never touches what is in the folder.
func moveDirCtx(ctx context.Context, src, dst string) error {
	return moveLibraryDir(ctx, src, dst, true)
}

// moveDir moves a folder that came from a download client. allowRename=false
// always takes the copy-then-remove route, which places regular files only and
// leaves receipt and repair files (.nzb, .par2, .sfv ...) behind. On the slow
// (cross-filesystem) path the recursive copy honours ctx; if ctx is cancelled
// the partial destination is removed but the source is left intact, so the
// still-seeding source is never removed after a cancelled or failed copy.
//
// Library-internal moves must not use it: the filtering and the artifact
// sweep below are right for a download and destroy a user's own files in a
// library folder. They go through moveLibraryDir.
func moveDir(ctx context.Context, src, dst string, allowRename bool) error {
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
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("destination already exists: %s", dst)
	}

	if err := os.MkdirAll(filepath.Dir(dst), dirperm.Library()); err != nil {
		return fmt.Errorf("create parent dir: %w", err)
	}

	// Fast path: same filesystem. Rename moves the folder wholesale, so any
	// download artifacts (.nzb receipts, .par2 volumes) ride along, so sweep
	// them out of the destination afterwards to match the filtering the
	// copy-based paths do at placement time. Archive volumes are not swept:
	// the folder has left the client, so they are all that is left of them.
	if allowRename {
		if err := os.Rename(src, dst); err == nil {
			removeDownloadArtifacts(dst)
			return nil
		}
	}

	// Slow path: recursive copy, then verify, then remove.
	if err := copyDirFiltered(ctx, src, dst, isReceiptOrRepairFile); err != nil {
		_ = os.RemoveAll(dst)
		return fmt.Errorf("copy dir: %w", err)
	}
	// The copy completed without error (and without cancellation — copyDirContext
	// returns ctx.Err() on cancel). Only now is it safe to remove the source.
	// A failure here leaves dst complete, so it must not look like a failed
	// copy: callers that own dst decide whether leftovers matter (#3897).
	if err := os.RemoveAll(src); err != nil {
		return sourceNotRemoved(err)
	}
	return nil
}

// ErrSourceNotRemoved marks a move whose copy finished but whose source could
// not be deleted afterwards (a download folder the client left unwritable to
// Bindery's user). The destination is complete and verified at that point, so
// the error is distinguishable from a failed copy. Import paths absorb it with
// a warning; library-internal moves still report it (#3897).
var ErrSourceNotRemoved = errors.New("source could not be removed after the copy")

func sourceNotRemoved(err error) error {
	return fmt.Errorf("%w: %w", ErrSourceNotRemoved, err)
}

// MoveDownloadDirMergeCtx is MoveDirMergeCtx for a download folder: a source
// that cannot be deleted once everything was placed is a warning, not a
// failure, so the import is not retried into a duplicate folder (#3897).
func MoveDownloadDirMergeCtx(ctx context.Context, src, dst string) ([]string, error) {
	skipped, err := MoveDirMergeCtx(ctx, src, dst)
	if errors.Is(err, ErrSourceNotRemoved) {
		slog.Warn("download folder copied into the library but could not be removed; leaving it for the operator",
			"src", src, "dst", dst, "error", err)
		return skipped, nil
	}
	return skipped, err
}

// MoveDownloadFileCtx is MoveFileCtx for a file that came from a download,
// with the same leftover-source tolerance as MoveDownloadDirCtx (#3897).
func MoveDownloadFileCtx(ctx context.Context, src, dst string) error {
	err := MoveFileCtx(ctx, src, dst)
	if errors.Is(err, ErrSourceNotRemoved) {
		slog.Warn("download file copied into the library but could not be removed; leaving it for the operator",
			"src", src, "dst", dst, "error", err)
		return nil
	}
	return err
}

// MoveDirMergeCtx is moveDirCtx's merge-aware sibling — see CopyDirMergeCtx
// for the shared rationale. The os.Rename fast path is not attempted at all:
// renaming a directory onto an existing non-empty one fails on essentially
// every filesystem rather than merging, so a merge always takes the
// recursive-copy-then-remove route.
//
// Unlike MoveDirCtx, src is only removed when nothing was skipped. If any
// file was skipped (a same-named file already existed at the destination),
// that file's only copy still lives in src — deleting src wholesale would
// destroy it. src is left in place for a human to reconcile manually, and
// the skipped list is returned so the caller can surface it rather than
// leaving it silent.
func MoveDirMergeCtx(ctx context.Context, src, dst string) (skipped []string, err error) {
	info, err := os.Stat(src)
	if err != nil {
		return nil, fmt.Errorf("stat source dir: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("source is not a directory: %s", src)
	}
	if err := checkDestNotInsideSource("move", src, dst); err != nil {
		return nil, err
	}
	skipped, err = mergeCopyDirFiltered(ctx, src, dst, isReceiptOrRepairFile)
	if err != nil {
		return skipped, fmt.Errorf("copy dir: %w", err)
	}
	if len(skipped) > 0 {
		return skipped, nil
	}
	if err := os.RemoveAll(src); err != nil {
		return skipped, sourceNotRemoved(err)
	}
	return skipped, nil
}

// moveFileRename and moveFileCopy are indirection seams over os.Rename and
// copyFileCtx so tests can exercise MoveFileCtx's cross-filesystem fallback
// without an actual second filesystem (and inject a short copy to verify the
// size-mismatch data-safety branch). Production always uses the real
// functions; tests override these in-process and restore them.
var (
	moveFileRename = os.Rename
	moveFileCopy   = copyFileCtx
)

// commitStagedRename is the rename StagedImport's commit uses to promote a
// staged file onto its destination. It is a seam so tests can make one file's
// promotion fail (a plain I/O failure, not an ownership conflict) without
// planting an obstacle at the destination, which the ebook collision suffix
// (#3560) now steers around. Production always uses promoteNoReplace.
var commitStagedRename = promoteNoReplace

// commitLink is the hard link promoteNoReplace tries first. A seam so tests
// can simulate a filesystem without hardlink support.
var commitLink = os.Link

// promoteNoReplace moves staged to dst without ever replacing what is at dst.
// os.Rename replaces silently, so a file that appeared at dst after the
// caller's existence check (or a caller that never checked, as Fix match once
// did) was destroyed.
//
// It hard links staged to dst, which the kernel refuses with EEXIST when dst
// exists, then removes the staged name. Where the filesystem cannot hard link
// (FAT, some network mounts), it copies staged to dst with O_CREATE|O_EXCL,
// which refuses an existing dst the same way, then removes staged. renameat2
// with RENAME_NOREPLACE would be one syscall, but it is Linux only and not
// offered by every filesystem, so it would need the same fallback.
//
// A refusal returns an error matching fs.ErrExist and leaves both files as
// they were.
func promoteNoReplace(staged, dst string) error {
	err := commitLink(staged, dst)
	if err == nil {
		if rmErr := os.Remove(staged); rmErr != nil {
			slog.Warn("promoted a staged file but could not remove its staging name", "staged", staged, "error", rmErr)
		}
		return nil
	}
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("destination already exists, not replacing it: %w", err)
	}
	if cerr := copyFileExclusiveCtx(context.Background(), staged, dst); cerr != nil {
		if errors.Is(cerr, fs.ErrExist) {
			return fmt.Errorf("destination already exists, not replacing it: %w", cerr)
		}
		return fmt.Errorf("link failed (%v), then exclusive copy: %w", err, cerr)
	}
	if rmErr := os.Remove(staged); rmErr != nil {
		slog.Warn("promoted a staged file but could not remove its staging name", "staged", staged, "error", rmErr)
	}
	return nil
}

// MoveFileCtx moves src to dst, creating dst's parent directory. It tries a
// rename first (same filesystem, instant); otherwise it copies, verifies the
// size, then removes the source. It returns ctx.Err() if the context is
// cancelled during the cross-filesystem copy phase.
func MoveFileCtx(ctx context.Context, src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), dirperm.Library()); err != nil {
		return fmt.Errorf("create dir: %w", err)
	}

	if err := moveFileRename(src, dst); err == nil {
		return nil
	}

	if err := moveFileCopy(ctx, src, dst); err != nil {
		return fmt.Errorf("copy file: %w", err)
	}

	srcInfo, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("stat source: %w", err)
	}
	dstInfo, err := os.Stat(dst)
	if err != nil {
		return fmt.Errorf("stat destination: %w", err)
	}
	if srcInfo.Size() != dstInfo.Size() {
		_ = os.Remove(dst)
		return fmt.Errorf("size mismatch: src=%d dst=%d", srcInfo.Size(), dstInfo.Size())
	}

	if err := os.Remove(src); err != nil {
		return sourceNotRemoved(err)
	}
	return nil
}

// CopyFileCtx copies src to dst without removing the source (the "copy"
// import mode), so torrent clients keep seeding from the download location.
// It returns ctx.Err() if the context is cancelled during the copy.
func CopyFileCtx(ctx context.Context, src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), dirperm.Library()); err != nil {
		return fmt.Errorf("create dir: %w", err)
	}
	return copyFileCtx(ctx, src, dst)
}

// StagedImport places src at a sibling of dst (the "staging" path) so the
// caller can write a book_files row pointing at dst before any user-visible
// file appears at dst, then atomically promote it via the returned commit
// function. This is the importer-atomicity primitive used by Wave 4 finding
// 23 to close the move-then-DB-update gap: previously the importer landed
// the file at its final destination first and wrote the DB row second, which
// meant a transient SQLite error left the file orphaned on disk with no
// book_files row — the user saw "not imported" in the queue and re-grabbed,
// silently duplicating the file under " (2)".
//
// The contract:
//
//   - On success Stage produces a file at a path inside filepath.Dir(dst)
//     whose name is dst's basename plus a per-call random suffix. The caller
//     can now perform any DB work that should be reversible without leaving
//     a half-imported file in the library.
//   - commit performs an os.Rename(staged, dst). On POSIX same-filesystem
//     this is atomic; both sides of StagedImport require the staged path to
//     be on the same filesystem as dst (which it is by construction since
//     they share a directory).
//   - rollback removes the staged file and returns. It is safe to call
//     after a successful commit (it becomes a no-op because the staged path
//     no longer exists).
//
// Hardlink mode is supported: a hard link is created at the staging path,
// then renamed onto dst. The inode count of the source ends up at 2 (source
// + dst), matching the non-staged hardlink mode exactly.
//
// Copy mode invokes the existing copyFileCtx, which (Wave 4 / finding 24)
// surfaces NFS-deferred write errors via an explicit Close.
//
// Move mode tries os.Rename(src, staging) first (same-filesystem fast path)
// and falls back to copy + Remove(src) on cross-filesystem. The source is
// only removed after the staged copy has been Sync+Close'd successfully, so
// a failure in the slow-path copy never destroys the still-seeding source.
//
// The mode strings match those used by scanner.go: "hardlink", "copy",
// and the default (anything else) is move.
func StagedImport(ctx context.Context, mode, src, dst string) (stagedPath string, commit func() error, rollback func(), err error) {
	if err := os.MkdirAll(filepath.Dir(dst), dirperm.Library()); err != nil {
		return "", nil, nil, fmt.Errorf("create dir: %w", err)
	}
	staged := stagingPath(dst)

	// movedSrcViaRename and movedSrcInPlace control rollback / post-commit
	// cleanup for move mode:
	//
	//   - movedSrcViaRename: the same-fs fast path used os.Rename(src,
	//     staged). On rollback we reverse it (atomic) so the still-seeding
	//     source survives a commit failure (Wave 4 / finding 23 regression
	//     guard against issue #705 finding 1).
	//
	//   - movedSrcInPlace: the cross-fs slow path COPIED src to staged and
	//     left src intact. The source is only removed AFTER commit succeeds;
	//     this preserves the "never destroy still-seeding source after a
	//     failed import" invariant in the slow path too.
	movedSrcViaRename := false
	movedSrcInPlace := false

	switch mode {
	case "hardlink":
		if err := osLink(src, staged); err != nil {
			// Non-EXDEV errors (permissions, missing source) fail loudly.
			if !crossDeviceErr(err) {
				return "", nil, nil, fmt.Errorf("stage hardlink: %w", err)
			}
			// src and staged turned out to be on different mounts despite
			// hardlink mode being selected (e.g. two bind mounts sharing a
			// device id, or an operator forcing import.mode=hardlink). Fall
			// back to COPY: unlike a move it preserves seeding (src is left in
			// place), at the cost of extra disk.
			if cerr := copyFileCtx(ctx, src, staged); cerr != nil {
				return "", nil, nil, fmt.Errorf("stage hardlink cross-device copy fallback: %w", cerr)
			}
		}
	case "copy":
		if err := copyFileCtx(ctx, src, staged); err != nil {
			return "", nil, nil, fmt.Errorf("stage copy: %w", err)
		}
	default: // move
		moved, err := stageMove(ctx, src, staged)
		if err != nil {
			return "", nil, nil, err
		}
		movedSrcViaRename = moved
		movedSrcInPlace = !moved
	}

	committed := false
	commit = func() error {
		if err := commitStagedRename(staged, dst); err != nil {
			return fmt.Errorf("commit staged file: %w", err)
		}
		committed = true
		// Slow-path move: src was copied + left in place; the post-commit
		// removal happens here so a commit failure never destroys the
		// source. A failure to remove src after a successful commit is
		// non-fatal (move-mode cleanup elsewhere prunes leftover sources);
		// log + ignore so the imported file is still recorded as success.
		if movedSrcInPlace {
			if err := os.Remove(src); err != nil {
				// Returning nil because the import has succeeded; the
				// orphan source is a cosmetic leak, not a failure.
				return nil
			}
		}
		return nil
	}
	rollback = func() {
		if committed {
			return
		}
		if movedSrcViaRename {
			// Same-fs path: put the source back. Both endpoints are on
			// the same filesystem (we used os.Rename in stageMove), so
			// this is atomic on POSIX. If it fails, fall through and
			// remove the staged file anyway — losing the source is
			// preferable to leaving an orphan stage that re-runs of the
			// importer keep tripping over.
			if err := os.Rename(staged, src); err == nil {
				return
			}
		}
		// Cross-fs path: src is still in place; just delete the staged
		// copy. The src survives untouched and a retry can re-import it.
		_ = os.Remove(staged)
	}
	return staged, commit, rollback, nil
}

// stagingPath returns a sibling of dst with a random suffix appended. The
// staged file lives in the same directory as dst so the final os.Rename is
// guaranteed to be on the same filesystem (atomic on POSIX). The "{dst}"
// basename prefix means a directory listing makes the staged file obviously
// related to the final import, which helps an operator debugging a crashed
// import (Wave 4 / finding 23). The ".bindery-stage-" infix is recognisable
// enough to write a manual cleanup script against if needed.
func stagingPath(dst string) string {
	base := filepath.Base(dst)
	// time.Now().UnixNano() is sufficient uniqueness for a serial importer;
	// the importer holds a per-download lock so two stage calls for the same
	// dst cannot race.
	return filepath.Join(filepath.Dir(dst), fmt.Sprintf(".bindery-stage-%d-%s", time.Now().UnixNano(), base))
}

// stageMove relocates src to staged. It tries os.Rename first (same-fs fast
// path: O(1) and src disappears in the same syscall); on cross-fs it falls
// back to a Sync+Close'd copy and leaves src intact. The caller's commit
// closure is responsible for removing src after the staged file has been
// promoted to dst — keeping src around until commit means a failed import
// can always restore "src still on disk, nothing in library".
//
// The returned bool is true when the fast path was used. The caller's
// rollback logic uses it to decide whether to restore src by reversing the
// rename (fast path) or to do nothing about src because it was never
// touched (slow path).
func stageMove(ctx context.Context, src, staged string) (movedViaRename bool, err error) {
	if err := os.Rename(src, staged); err == nil {
		return true, nil
	}
	if err := copyFileCtx(ctx, src, staged); err != nil {
		return false, fmt.Errorf("stage move (slow path): %w", err)
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		return false, fmt.Errorf("stat source: %w", err)
	}
	stagedInfo, err := os.Stat(staged)
	if err != nil {
		return false, fmt.Errorf("stat staged: %w", err)
	}
	if srcInfo.Size() != stagedInfo.Size() {
		_ = os.Remove(staged)
		return false, fmt.Errorf("size mismatch: src=%d staged=%d", srcInfo.Size(), stagedInfo.Size())
	}
	return false, nil
}

// MoveDirCtx moves a library folder (with all its contents) to dst, which must
// not already exist. It is for library-internal moves such as Rename files and
// never filters or sweeps what the folder holds; a folder from a download goes
// through MoveDownloadDirCtx. It tries a rename first, else a recursive copy
// that keeps symlinks, verified entry by entry, followed by removal of the
// source (see moveLibraryDir). It returns ctx.Err() if the context is
// cancelled. Unlike the previous detached-goroutine implementation, the copy
// is performed inline with per-entry cancellation checks: when ctx fires the
// copy stops promptly and the source is NOT removed. A cancelled or shut-down
// import therefore can never delete the still-seeding source after the fact.
func MoveDirCtx(ctx context.Context, src, dst string) error {
	return moveDirCtx(ctx, src, dst)
}

// ErrDownloadDirIsSymlink is returned by MoveDownloadDirCtx when the download
// folder itself is a symlink. Moving it would put the link, not a folder, into
// the library, and copying through it would import whatever it points at.
var ErrDownloadDirIsSymlink = errors.New("download folder is a symlink")

// ErrLinkLeftInLibrary is returned by MoveDownloadDirCtx when, after a move,
// the placed folder still holds a symlink or special file that could not be
// removed. The import fails loudly rather than succeeding with the link in
// place, where a media server reading the library would follow it.
var ErrLinkLeftInLibrary = errors.New("imported folder still holds a symlink or special file")

// refuseSymlinkedDownloadDir returns ErrDownloadDirIsSymlink when src is
// itself a symlink (Lstat). Every download placement mode calls it, not only
// move: copying or hardlinking through the link would import whatever it
// names. An Lstat error returns nil and is left to the caller's own stat,
// which already reports a missing source. Library internal moves
// (reorganize) never call it.
func refuseSymlinkedDownloadDir(src string) error {
	if li, err := os.Lstat(src); err == nil && li.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrDownloadDirIsSymlink, src)
	}
	return nil
}

// maxReportedEntries caps how many non-regular entries a log line names.
const maxReportedEntries = 10

// MoveDownloadDirCtx is MoveDirCtx for a folder that came from a download
// client. A download is untrusted input: whoever built the release decides
// what is in it, symlinks included ("cover.jpg -> /config/bindery.db"). The
// rename fast path moves a folder wholesale and cannot filter, so:
//
//   - a source that is itself a symlink is refused (ErrDownloadDirIsSymlink);
//   - a source tree holding any symlink, device, fifo or socket skips the
//     rename and takes the copy-then-remove path, which places regular files
//     only, so the link never lands in the library at all;
//   - a clean tree keeps the cheap rename, and the placed folder is checked
//     again afterwards. Anything non-regular found then is removed, and if
//     that fails the import fails with ErrLinkLeftInLibrary.
//
// Library-internal moves (reorganize) use MoveDirCtx, which keeps an
// operator's own links exactly as they were.
func MoveDownloadDirCtx(ctx context.Context, src, dst string) error {
	li, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("stat source dir: %w", err)
	}
	if li.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s", ErrDownloadDirIsSymlink, src)
	}
	found, scanErr := nonRegularEntries(src)
	if scanErr != nil || len(found) > 0 {
		// A tree that cannot be fully read cannot be shown clean, so it takes
		// the filtering copy as well.
		slog.Warn("download folder holds symlinks or special files, copying its regular files instead of moving the folder",
			"src", src, "entries", capEntries(found), "count", len(found), "scanError", scanErr)
		return absorbSourceNotRemoved(moveDir(ctx, src, dst, false), src, dst)
	}
	if err := moveDir(ctx, src, dst, true); err != nil {
		if !errors.Is(err, ErrSourceNotRemoved) {
			return err
		}
		slog.Warn("download folder copied into the library but could not be removed; leaving it for the operator",
			"src", src, "dst", dst, "error", err)
	}
	return ensureNoNonRegularEntries(dst)
}

// nonRegularEntries lists every entry under root that is neither a regular
// file nor a directory. WalkDir reads entries without following links, so a
// link to a directory is listed, not entered.
func nonRegularEntries(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			out = append(out, path)
		}
		return nil
	})
	return out, err
}

// ensureNoNonRegularEntries removes any non-regular entry under dir and
// returns ErrLinkLeftInLibrary if one could not be removed or the tree could
// not be checked. Only reached after a rename of a tree that was clean a
// moment earlier, so finding anything here means it changed in between.
func ensureNoNonRegularEntries(dir string) error {
	found, err := nonRegularEntries(dir)
	if err != nil {
		return fmt.Errorf("%w: could not check %s: %w", ErrLinkLeftInLibrary, dir, err)
	}
	var left []string
	for _, p := range found {
		if rmErr := os.Remove(p); rmErr != nil {
			slog.Error("could not remove a symlink or special file from an imported folder", "path", p, "error", rmErr)
			left = append(left, p)
			continue
		}
		slog.Warn("removed a symlink or special file from an imported folder", "path", p)
	}
	if len(left) > 0 {
		return fmt.Errorf("%w: %v", ErrLinkLeftInLibrary, capEntries(left))
	}
	return nil
}

func capEntries(entries []string) []string {
	if len(entries) > maxReportedEntries {
		return entries[:maxReportedEntries]
	}
	return entries
}

// CopyDirCtx copies a directory tree from src to dst without removing the
// source ("copy" import mode, so the download client keeps seeding). It
// returns ctx.Err() if the context is cancelled. The copy honours ctx per-entry; on cancellation the partial
// destination is removed and the source is left untouched.
func CopyDirCtx(ctx context.Context, src, dst string) error {
	return copyDirPublicCtx(ctx, src, dst)
}

// absorbSourceNotRemoved turns ErrSourceNotRemoved into a warning and nil.
func absorbSourceNotRemoved(err error, src, dst string) error {
	if errors.Is(err, ErrSourceNotRemoved) {
		slog.Warn("download folder copied into the library but could not be removed; leaving it for the operator",
			"src", src, "dst", dst, "error", err)
		return nil
	}
	return err
}
