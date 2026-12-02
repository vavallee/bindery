package db

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Backfill tuning. Every write is one short transaction over a batch, so the
// single database connection is handed back to request handlers between
// batches (the same shape as DownloadRepo.TrimTerminal).
const (
	sizeBackfillBatch       = 200
	sizeBackfillConcurrency = 4
	sizeBackfillFileTimeout = 10 * time.Second
	sizeBackfillPause       = 100 * time.Millisecond
)

// DiskSize returns the size of what a book_files path names: the file's length,
// or for a directory (an audiobook is often recorded as its whole folder) the
// sum of the regular files below it. ok is false when the path cannot be read,
// which callers treat as "unknown", never as 0.
//
// A symlink at the root is resolved first, because WalkDir does not descend
// into a root that is itself a link and would report an empty folder. A
// dangling or looping root fails to resolve and is unknown. Inside the tree
// symlinks are not followed, so a link cannot pull in a tree outside the
// library. The size is measured when asked; a folder's row is not refreshed
// when files are added to it later.
func DiskSize(path string) (size int64, ok bool) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return 0, false
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return 0, false
	}
	if !info.IsDir() {
		return info.Size(), true
	}
	err = filepath.WalkDir(resolved, func(_ string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.Type().IsRegular() {
			fi, ierr := d.Info()
			if ierr != nil {
				return ierr
			}
			size += fi.Size()
		}
		return nil
	})
	if err != nil {
		return 0, false
	}
	return size, true
}

// Synchronous measurement (Track, MoveToBook, UpdatePath) runs on an importer
// or scan goroutine, so it gets a deadline: a hung network mount makes the
// size unknown and the backfill picks the row up later. A call that outlives
// its deadline keeps running in the background; trackStatSlots caps how many
// can be stuck at once, and when all are taken the measurement is skipped.
var (
	trackStatTimeout = 5 * time.Second
	trackStatSlots   = make(chan struct{}, 16)
	measureFn        = DiskSize
)

// measured is the outcome of a synchronous measurement. known false with
// skipped false means the file really could not be read, which clears a stored
// size. skipped means nothing was learned (a folder row kept on purpose, a
// timeout, or no free slot while a mount hangs) and an existing row keeps its
// size and flag; a new row is then inserted as unknown.
type measured struct {
	size    int64
	known   bool
	skipped bool
}

// stored is what to write for a measurement: the size when known, else 0 so a
// stale figure is not left flagged as known.
// keepSQL is the SET fragment for an UPDATE of an existing row: the size and
// flag stay put when the measurement was skipped, else take the measured value.
// Its four arguments are keepArgs.
const keepSQL = `size_bytes = CASE WHEN ? THEN size_bytes ELSE ? END, size_known = CASE WHEN ? THEN size_known ELSE ? END`

func (m measured) keepArgs() []any {
	return []any{m.skipped, m.stored(), m.skipped, m.known}
}

func (m measured) stored() int64 {
	if m.known {
		return m.size
	}
	return 0
}

func measureWithDeadline(path string) measured {
	return measureWith(path, measureFn)
}

// measureWith is measureWithDeadline with the measuring function chosen by the
// caller. A negative size from fn means "leave the stored size alone".
func measureWith(path string, fn func(string) (int64, bool)) measured {
	select {
	case trackStatSlots <- struct{}{}:
	default:
		return measured{skipped: true} // pool full: say nothing about the row
	}
	type out struct {
		size int64
		ok   bool
	}
	ch := make(chan out, 1)
	go func() {
		defer func() { <-trackStatSlots }()
		s, ok := fn(path)
		ch <- out{s, ok}
	}()
	t := time.NewTimer(trackStatTimeout)
	defer t.Stop()
	select {
	case o := <-ch:
		if o.ok && o.size < 0 {
			return measured{skipped: true}
		}
		return measured{size: o.size, known: o.ok}
	case <-t.C:
		return measured{skipped: true} // timed out: say nothing about the row
	}
}

// SizeBackfillResult counts what one BackfillSizes pass did.
type SizeBackfillResult struct {
	Examined int // rows with an unknown size that the pass looked at
	Updated  int // rows given a measured size
	Skipped  int // rows left unknown: missing, unreadable or timed out
}

type sizeJob struct {
	id   int64
	path string
}

type sizeResult struct {
	id   int64
	path string
	size int64
}

// BackfillSizes measures rows whose size is still unknown (size_known = 0).
// It walks by id in batches: read a batch (the connection is free again once
// the rows are closed), stat the files with bounded concurrency and a time
// limit, then write the whole batch in one short transaction and pause.
// A file that is missing, unreadable or slow is skipped and stays unknown, so
// a later pass retries it; an empty file is stored as a known 0 and is never
// looked at again. It stops promptly when ctx is cancelled.
func (r *BookFileRepo) BackfillSizes(ctx context.Context) (SizeBackfillResult, error) {
	return r.backfillSizes(ctx, sizeBackfillBatch, sizeBackfillFileTimeout, sizeBackfillPause, DiskSize)
}

func (r *BookFileRepo) backfillSizes(ctx context.Context, batch int, timeout, pause time.Duration, measure func(string) (int64, bool)) (SizeBackfillResult, error) {
	var res SizeBackfillResult
	// A hung network mount can wedge a stat past its timeout. The slot stays
	// taken until the call really returns, so a dead mount costs at most
	// sizeBackfillConcurrency stuck goroutines, never an unbounded number.
	sem := make(chan struct{}, sizeBackfillConcurrency)
	var cursor int64
	for {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		jobs, err := r.unknownSizeBatch(ctx, cursor, batch)
		if err != nil {
			return res, err
		}
		if len(jobs) == 0 {
			return res, nil
		}
		cursor = jobs[len(jobs)-1].id
		res.Examined += len(jobs)

		var (
			mu     sync.Mutex
			closed bool
			done   []sizeResult
			wg     sync.WaitGroup
		)
		deadline := time.NewTimer(timeout)
	dispatch:
		for _, j := range jobs {
			select {
			case sem <- struct{}{}:
			case <-deadline.C:
				break dispatch
			case <-ctx.Done():
				break dispatch
			}
			wg.Add(1)
			go func(j sizeJob) {
				defer func() { <-sem; wg.Done() }()
				size, ok := measure(j.path)
				if !ok {
					return
				}
				mu.Lock()
				if !closed {
					done = append(done, sizeResult{id: j.id, path: j.path, size: size})
				}
				mu.Unlock()
			}(j)
		}
		// Wait for the stats in flight, but no longer than one timeout: a
		// stuck one is abandoned (its slot frees when the call returns).
		finished := make(chan struct{})
		go func() { wg.Wait(); close(finished) }()
		select {
		case <-finished:
		case <-time.After(timeout):
		case <-ctx.Done():
		}
		deadline.Stop()
		mu.Lock()
		closed = true
		batchDone := append([]sizeResult(nil), done...)
		mu.Unlock()

		if err := r.writeSizes(context.WithoutCancel(ctx), batchDone, &res, len(jobs)); err != nil {
			return res, err
		}
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(pause):
		}
	}
}

// writeSizes stores one batch in a single transaction and updates the counts.
// The size_known = 0 guard keeps a concurrent Track, which already wrote a
// fresher size, from being overwritten, and the path guard drops a result for
// a row that UpdatePath has since moved to another path.
func (r *BookFileRepo) writeSizes(ctx context.Context, done []sizeResult, res *SizeBackfillResult, batchLen int) error {
	if len(done) > 0 {
		tx, err := r.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("book_files size backfill begin: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		for _, d := range done {
			if _, err := tx.ExecContext(ctx,
				`UPDATE book_files SET size_bytes = ?, size_known = 1 WHERE id = ? AND path = ? AND size_known = 0`,
				d.size, d.id, d.path); err != nil {
				return fmt.Errorf("book_files size backfill update: %w", err)
			}
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("book_files size backfill commit: %w", err)
		}
	}
	res.Updated += len(done)
	res.Skipped += batchLen - len(done)
	return nil
}

func (r *BookFileRepo) unknownSizeBatch(ctx context.Context, afterID int64, limit int) ([]sizeJob, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, path FROM book_files WHERE size_known = 0 AND id > ? ORDER BY id LIMIT ?`, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("book_files size backfill list: %w", err)
	}
	defer rows.Close()
	var out []sizeJob
	for rows.Next() {
		var j sizeJob
		if err := rows.Scan(&j.id, &j.path); err != nil {
			return nil, fmt.Errorf("book_files size backfill scan: %w", err)
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// SizeTotals is the library's recorded size on disk.
type SizeTotals struct {
	TotalBytes   int64 // sum of every row whose size is known
	KnownFiles   int64
	UnknownFiles int64 // rows still waiting for the backfill, or unreadable
}

// TotalSizes sums book_files.size_bytes over rows whose size has been
// measured, and counts the rows still unknown so a caller can say the figure
// is partial. While UnknownFiles is above 0 the number is a floor, not a total.
func (r *BookFileRepo) TotalSizes(ctx context.Context) (SizeTotals, error) {
	var t SizeTotals
	err := r.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(CASE WHEN size_known = 1 THEN size_bytes END), 0),
		        COALESCE(SUM(size_known = 1), 0), COALESCE(SUM(size_known = 0), 0)
		 FROM book_files`).Scan(&t.TotalBytes, &t.KnownFiles, &t.UnknownFiles)
	if err != nil {
		return t, fmt.Errorf("book_files total sizes: %w", err)
	}
	return t, nil
}
