package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/models"
)

// stubCalibreSyncer is a no-op CalibreSyncer for wiring tests.
type stubCalibreSyncer struct{ called int }

func (s *stubCalibreSyncer) RunSync(_ context.Context) { s.called++ }

// stubRecommender is a no-op RecommendationEngine.
type stubRecommender struct{ called int }

func (s *stubRecommender) Run(_ context.Context, _ int64) error {
	s.called++
	return nil
}

// stubHCSyncer is a no-op HCListSyncer.
type stubHCSyncer struct{ called int }

func (s *stubHCSyncer) Sync(_ context.Context) error {
	s.called++
	return nil
}

// TestWithHistory checks the repo WithHistory wires is the one the scheduler
// records into (#1846): a stalled download it gives up on leaves a history
// event there. Pinning the stored pointer instead would pass with the
// recording removed and fail on a harmless wrapper.
func TestWithHistory(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatalf("OpenMemory: %v", err)
	}
	defer database.Close()
	ctx := context.Background()
	downloads := db.NewDownloadRepo(database)
	dl := &models.Download{GUID: "history-guid", Title: "Stalled Release", Status: models.DownloadStatusDownloading, Protocol: "torrent"}
	if err := downloads.Create(ctx, dl); err != nil {
		t.Fatalf("create: %v", err)
	}

	s := &Scheduler{downloads: downloads, blocklist: db.NewBlocklistRepo(database)}
	h := db.NewHistoryRepo(database)
	s.WithHistory(h)
	s.handleStalledDownload(ctx, dl, nil, downloader.StallClientReported)

	events, err := h.List(ctx)
	if err != nil {
		t.Fatalf("list history: %v", err)
	}
	if len(events) == 0 {
		t.Fatal("no history recorded through the repo WithHistory wired")
	}
}

// TestOptionalSyncerJobsRunTheWiredSyncers checks each optional syncer wired
// through its setter is the one its scheduled job calls (#1846): the Calibre
// sync, the recommender and the Hardcover list sync each run once when their
// job fires. Pinning the stored instance instead would still pass if the
// scheduler stopped invoking them.
func TestOptionalSyncerJobsRunTheWiredSyncers(t *testing.T) {
	// The base jobs Start always registers come first, so the optional ones
	// are the entries after them. Counting them from a bare scheduler keeps
	// this test from hardcoding the number.
	bare := &Scheduler{cron: cron.New(cron.WithSeconds())}
	bare.Start()
	base := len(bare.cron.Entries())
	bare.Stop()

	cs, rec, hc := &stubCalibreSyncer{}, &stubRecommender{}, &stubHCSyncer{}
	s := &Scheduler{cron: cron.New(cron.WithSeconds())}
	s.WithCalibreSyncer(cs)
	s.WithRecommender(rec)
	s.WithHardcoverSyncer(hc)
	s.Start()
	defer s.Stop()

	ran := 0
	for _, e := range s.cron.Entries() {
		if int(e.ID) > base {
			e.Job.Run()
			ran++
		}
	}
	if ran != 3 {
		t.Fatalf("ran %d optional jobs, want 3 (one per wired syncer)", ran)
	}
	if cs.called != 1 || rec.called != 1 || hc.called != 1 {
		t.Errorf("calls: calibre %d, recommender %d, hardcover %d; want 1 each", cs.called, rec.called, hc.called)
	}
}

// TestStart_WithAllOptionalSyncers verifies that Start registers the additional
// cron entries for each optional syncer (calibre, recommender, hardcover).
func TestStart_WithAllOptionalSyncers(t *testing.T) {
	s := &Scheduler{
		cron:          cron.New(cron.WithSeconds()),
		calibreSyncer: &stubCalibreSyncer{},
		recommender:   &stubRecommender{},
		hcSyncer:      &stubHCSyncer{},
	}
	s.Start()
	defer s.Stop()

	// 5 base jobs + 3 optional jobs = 8.
	if got, want := len(s.cron.Entries()), 8; got != want {
		t.Errorf("expected %d entries with all optional syncers, got %d", want, got)
	}
}

type stubNotificationDeliverer struct{ runs int }

func (s *stubNotificationDeliverer) DeliverDue(_ context.Context) { s.runs++ }

// TestWithNotificationDeliverer_RegistersAMinuteJob: the tick is what retries
// failed webhooks and sends what a restart left queued (#4059).
func TestWithNotificationDeliverer_RegistersAMinuteJob(t *testing.T) {
	s := &Scheduler{cron: cron.New(cron.WithSeconds())}
	d := &stubNotificationDeliverer{}
	s.WithNotificationDeliverer(d)
	entries := s.cron.Entries()
	if len(entries) != 1 || !hasEntryWithDelay(entries, time.Minute) {
		t.Fatalf("entries = %d, want one job every minute", len(entries))
	}
	entries[0].Job.Run()
	if d.runs != 1 {
		t.Fatalf("runs = %d, want the job to run a delivery pass", d.runs)
	}
}

// stubCalibreDeliverer counts passes.
type stubCalibreDeliverer struct{ runs int }

func (s *stubCalibreDeliverer) RunDeliveries(_ context.Context) { s.runs++ }

// TestWithCalibreDeliverer_RegistersAMinuteJob: the delivery job runs every
// minute when a deliverer is wired, which is what delivers a book imported
// while Calibre was closed once it is back (#2832). No deliverer, no job.
func TestWithCalibreDeliverer_RegistersAMinuteJob(t *testing.T) {
	s := &Scheduler{cron: cron.New(cron.WithSeconds())}
	s.WithCalibreDeliverer(nil)
	if n := len(s.cron.Entries()); n != 0 {
		t.Fatalf("nil deliverer registered %d jobs", n)
	}
	d := &stubCalibreDeliverer{}
	s.WithCalibreDeliverer(d)
	entries := s.cron.Entries()
	if len(entries) != 1 || !hasEntryWithDelay(entries, time.Minute) {
		t.Fatalf("entries = %d, want one job every minute", len(entries))
	}
	entries[0].Job.Run()
	if d.runs != 1 {
		t.Fatalf("runs = %d, want the job to run a delivery pass", d.runs)
	}
}
