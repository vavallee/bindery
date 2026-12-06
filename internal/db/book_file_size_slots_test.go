package db

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// hang makes every measurement block until the returned release func runs,
// with a short deadline, and restores the globals afterwards.
func hang(t *testing.T) (release func()) {
	t.Helper()
	oldTimeout, oldFn := trackStatTimeout, measureFn
	ch := make(chan struct{})
	var once sync.Once
	rel := func() { once.Do(func() { close(ch) }) }
	trackStatTimeout = 30 * time.Millisecond
	measureFn = func(string) (int64, bool) { <-ch; return 1, true }
	t.Cleanup(func() {
		rel()
		trackStatTimeout, measureFn = oldTimeout, oldFn
	})
	return rel
}

func fillSlots(t *testing.T) {
	t.Helper()
	for i := 0; i < cap(trackStatSlots); i++ {
		trackStatSlots <- struct{}{}
	}
	t.Cleanup(func() {
		for len(trackStatSlots) > 0 {
			<-trackStatSlots
		}
	})
}

// A timeout and an exhausted slot pool must leave an already known row alone
// on every writer, and insert a new row as unknown.
func TestTimeoutAndFullPoolKeepKnownSize(t *testing.T) {
	for _, mode := range []string{"timeout", "pool-full"} {
		t.Run(mode, func(t *testing.T) {
			d, author, book := openTestDB(t)
			ctx := context.Background()
			r := NewBookFileRepo(d)
			dir := t.TempDir()
			known := writeSized(t, dir, "k.epub", 123)
			if err := r.Add(ctx, book.ID, models.MediaTypeEbook, known); err != nil {
				t.Fatal(err)
			}
			other := &models.Book{ForeignID: "OL7W", AuthorID: author.ID, Title: "O", SortTitle: "O", Monitored: true}
			if err := NewBookRepo(d).Create(ctx, other); err != nil {
				t.Fatal(err)
			}

			hang(t)
			if mode == "pool-full" {
				fillSlots(t)
			}

			// Track again (rescan).
			if _, err := r.Track(ctx, book.ID, models.MediaTypeEbook, known); err != nil {
				t.Fatal(err)
			}
			if s, k := sizeRow(t, d, known); s != 123 || k != 1 {
				t.Fatalf("track: size=%d known=%d, want 123/1", s, k)
			}
			// MoveToBook re-point.
			if _, err := r.MoveToBook(ctx, other.ID, models.MediaTypeEbook, known); err != nil {
				t.Fatal(err)
			}
			if s, k := sizeRow(t, d, known); s != 123 || k != 1 {
				t.Fatalf("movetobook: size=%d known=%d, want 123/1", s, k)
			}
			// UpdatePath.
			var id int64
			if err := d.QueryRow(`SELECT id FROM book_files WHERE path = ?`, known).Scan(&id); err != nil {
				t.Fatal(err)
			}
			moved := dir + "/moved.epub"
			if err := r.UpdatePath(ctx, id, moved); err != nil {
				t.Fatal(err)
			}
			if s, k := sizeRow(t, d, moved); s != 123 || k != 1 {
				t.Fatalf("updatepath: size=%d known=%d, want 123/1", s, k)
			}
			// A new row is unknown, not 0 known.
			if err := r.Add(ctx, book.ID, models.MediaTypeEbook, dir+"/new.epub"); err != nil {
				t.Fatal(err)
			}
			if s, k := sizeRow(t, d, dir+"/new.epub"); s != 0 || k != 0 {
				t.Fatalf("new row: size=%d known=%d, want 0/0", s, k)
			}
		})
	}
}

// All 16 slots stuck: further calls return at once as skipped, and the
// slots are usable again once the hung calls return.
func TestMeasureSlotsExhaustAndRecover(t *testing.T) {
	release := hang(t)
	n := cap(trackStatSlots)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = measureWithDeadline("/x") }()
	}
	wg.Wait() // each timed out at 30ms but its goroutine still holds a slot
	if len(trackStatSlots) != n {
		t.Fatalf("slots held = %d, want %d", len(trackStatSlots), n)
	}
	start := time.Now()
	if m := measureWithDeadline("/y"); !m.skipped || m.known {
		t.Fatalf("full pool: %+v, want skipped", m)
	}
	if time.Since(start) > 20*time.Millisecond {
		t.Fatal("a full pool must refuse immediately, not wait")
	}
	release()
	deadline := time.Now().Add(2 * time.Second)
	for len(trackStatSlots) > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(trackStatSlots) != 0 {
		t.Fatal("slots did not free after the hung calls returned")
	}
}

// Concurrent callers with a mix of fast and hung measurements; run with -race.
func TestMeasureWithConcurrent(t *testing.T) {
	oldTimeout := trackStatTimeout
	trackStatTimeout = 20 * time.Millisecond
	t.Cleanup(func() { trackStatTimeout = oldTimeout })
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			slow := i%4 == 0
			m := measureWith("/p", func(string) (int64, bool) {
				if slow {
					time.Sleep(60 * time.Millisecond)
				}
				return int64(i), true
			})
			if !slow && m.known && m.size != int64(i) {
				t.Errorf("i=%d got size %d", i, m.size)
			}
			if m.known && m.skipped {
				t.Errorf("known and skipped together: %+v", m)
			}
		}(i)
	}
	wg.Wait()
	deadline := time.Now().Add(2 * time.Second)
	for len(trackStatSlots) > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(trackStatSlots) != 0 {
		t.Fatalf("slots leaked: %d", len(trackStatSlots))
	}
}
