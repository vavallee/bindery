package db

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// BenchmarkReadDuringWrite measures how long a queue poll waits while the rest
// of the process is busy (#2147). One goroutine runs write transactions shaped
// like a library scan batch (500 row updates each) and another pages through
// the Books list over and over, both on the writer. Each benchmark op is the read set of one
// GET /api/v1/queue: the auth middleware's user lookups, the active downloads,
// the download client and the book refs.
//
//   - single: every statement on the writer, as before the read pool.
//   - queue_only: the queue reads on the pool, the auth reads still on the
//     writer. It shows why the auth provider is routed too: the request still
//     waits for the writer, just at a different step.
//   - pooled: what ships. All reads on the pool, every write on the writer.
//
// Run it with
//
//	go test -run '^$' -bench ReadDuringWrite -benchtime 3s ./internal/db/
func BenchmarkReadDuringWrite(b *testing.B) {
	for _, mode := range []string{"single", "queue_only", "pooled"} {
		b.Run(mode, func(b *testing.B) { benchReadDuringWrite(b, mode) })
	}
}

func benchReadDuringWrite(b *testing.B, mode string) {
	path := filepath.Join(b.TempDir(), "bench.db")
	writer, err := Open(path)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = writer.Close() })
	bookIDs := seedReadDuringWrite(b, writer)

	authHandle, queueHandle := writer, writer
	if mode != "single" {
		pool, err := OpenReadPool(path)
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { _ = pool.Close() })
		queueHandle = pool
		if mode == "pooled" {
			authHandle = pool
		}
	}
	users := NewUserRepo(authHandle)
	downloads := NewDownloadRepo(queueHandle)
	clients := NewDownloadClientRepo(queueHandle)
	refs := NewBookRepo(queueHandle)
	// The Books page stays on the writer in every mode, as it does in the
	// shipped wiring: only the queue and auth reads moved.
	books := NewBookRepo(writer)

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	var commits, pages atomic.Int64
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; ctx.Err() == nil; i++ {
			tx, err := writer.BeginTx(ctx, nil)
			if err != nil {
				return
			}
			for j := 0; j < 500; j++ {
				id := (i*500+j)%20000 + 1
				if _, err := tx.ExecContext(ctx, "UPDATE books SET updated_at = ? WHERE id = ?", time.Now().UTC(), id); err != nil {
					_ = tx.Rollback()
					return
				}
			}
			if err := tx.Commit(); err != nil {
				return
			}
			commits.Add(1)
		}
	}()
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			if _, _, err := books.ListPageFiltered(ctx, BookListFilter{Sort: "title-az"}, 50, 0); err == nil {
				pages.Add(1)
			}
		}
	}()

	time.Sleep(50 * time.Millisecond)
	since := time.Now().Add(-7 * 24 * time.Hour)
	lat := make([]time.Duration, 0, b.N)
	commits.Store(0)
	pages.Store(0)
	began := time.Now()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		start := time.Now()
		if _, err := users.Count(ctx); err != nil {
			b.Fatal(err)
		}
		if _, err := users.GetSessionEpoch(ctx, 1); err != nil {
			b.Fatal(err)
		}
		if _, err := users.FirstAdminID(ctx); err != nil {
			b.Fatal(err)
		}
		if _, err := downloads.ListActive(ctx, since); err != nil {
			b.Fatal(err)
		}
		if _, err := clients.GetByID(ctx, 1); err != nil {
			b.Fatal(err)
		}
		if _, err := refs.RefsByIDs(ctx, bookIDs); err != nil {
			b.Fatal(err)
		}
		lat = append(lat, time.Since(start))
	}
	b.StopTimer()
	elapsed := time.Since(began).Seconds()
	cancel()
	wg.Wait()

	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	pct := func(p float64) float64 {
		return float64(lat[int(float64(len(lat)-1)*p)].Microseconds()) / 1000
	}
	b.ReportMetric(pct(0.50), "p50_ms")
	b.ReportMetric(pct(0.95), "p95_ms")
	b.ReportMetric(pct(0.99), "p99_ms")
	b.ReportMetric(pct(1), "max_ms")
	b.ReportMetric(float64(commits.Load())/elapsed, "write_tx/s")
	b.ReportMetric(float64(pages.Load())/elapsed, "books_pages/s")
}

// seedReadDuringWrite fills the database with 200 authors, 20,000 books and
// 300 active downloads, and returns the book ids the downloads point at.
func seedReadDuringWrite(b *testing.B, d *sql.DB) []int64 {
	b.Helper()
	tx, err := d.Begin()
	if err != nil {
		b.Fatal(err)
	}
	for a := 1; a <= 200; a++ {
		if _, err := tx.Exec("INSERT INTO authors (id, foreign_id, name, sort_name) VALUES (?, ?, ?, ?)",
			a, fmt.Sprintf("OL%dA", a), fmt.Sprintf("Author %d", a), fmt.Sprintf("%d, Author", a)); err != nil {
			b.Fatal(err)
		}
	}
	for i := 1; i <= 20000; i++ {
		title := fmt.Sprintf("Book %05d", i)
		if _, err := tx.Exec("INSERT INTO books (id, foreign_id, author_id, title, sort_title, sort_key) VALUES (?, ?, ?, ?, ?, ?)",
			i, fmt.Sprintf("OL%dW", i), i%200+1, title, title, title); err != nil {
			b.Fatal(err)
		}
	}
	ids := make([]int64, 0, 300)
	for i := 1; i <= 300; i++ {
		if _, err := tx.Exec("INSERT INTO downloads (guid, book_id, title, nzb_url, status) VALUES (?, ?, ?, ?, 'downloading')",
			fmt.Sprintf("g%d", i), i, fmt.Sprintf("Release %d", i), fmt.Sprintf("http://x/%d", i)); err != nil {
			b.Fatal(err)
		}
		ids = append(ids, int64(i))
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	return ids
}
