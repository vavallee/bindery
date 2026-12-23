package importer

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/downloader/slskd/slskdtest"
	"github.com/vavallee/bindery/internal/models"
)

func (f *slskdPollFixture) setQueueStall(t *testing.T, v string) {
	t.Helper()
	repo := db.NewSettingsRepo(f.sqlDB)
	if err := repo.Set(context.Background(), SettingSlskdQueueStallMinutes, v); err != nil {
		t.Fatal(err)
	}
	f.scanner.WithSettings(repo)
}

// #4607: the queued limit comes from slskd.queue_stall_minutes.
func TestSlskdQueueStall_SettingRaisesTheLimit(t *testing.T) {
	f := newSlskdPollFixture(t)
	f.setQueueStall(t, "120")
	dl := f.start(t, slskdGrabOpts{guid: "slskd:stallset"})
	f.fake.SetPlace(f.batchID(dl), 40)
	f.poll()

	f.now = f.now.Add(119 * time.Minute)
	f.poll()
	if got := f.get(t, dl.ID); got.Status != models.StateDownloading {
		t.Fatalf("at 119 minutes under a 120 minute setting: status %q", got.Status)
	}
	if f.fake.Count("DELETE ") != 0 {
		t.Fatal("cancelled before the configured limit")
	}

	f.now = f.now.Add(2 * time.Minute)
	f.poll()
	got := f.get(t, dl.ID)
	if got.Status != models.StateFailed || !strings.Contains(got.ErrorMessage, "within 120 minutes") {
		t.Errorf("status %q message %q, want failed naming 120 minutes", got.Status, got.ErrorMessage)
	}
	if f.fake.Count("DELETE ") != 1 {
		t.Errorf("the stalled transfer was not cancelled (DELETE calls %d)", f.fake.Count("DELETE "))
	}
}

// A shorter setting cancels earlier than the 30 minute default would.
func TestSlskdQueueStall_SettingLowersTheLimit(t *testing.T) {
	f := newSlskdPollFixture(t)
	f.setQueueStall(t, "5")
	dl := f.start(t, slskdGrabOpts{guid: "slskd:stalllow"})
	f.poll()
	f.now = f.now.Add(6 * time.Minute)
	f.poll()
	if got := f.get(t, dl.ID); got.Status != models.StateFailed || !strings.Contains(got.ErrorMessage, "within 5 minutes") {
		t.Errorf("status %q message %q", got.Status, got.ErrorMessage)
	}
}

// A value outside 5 to 1440, or not a whole number, is ignored.
func TestSlskdQueueStall_BadSettingFallsBackToTheDefault(t *testing.T) {
	for _, v := range []string{"4", "0", "-30", "1441", "99999999999999999999", "x", "", "30.5", " 30", "1e2"} {
		f := newSlskdPollFixture(t)
		f.setQueueStall(t, v)
		if q, b := f.scanner.slskdLimits(context.Background()); q != SlskdQueueStall || b != SlskdBytesStall {
			t.Errorf("setting %q: limits %s and %s, want the defaults", v, q, b)
		}
	}
	f := newSlskdPollFixture(t)
	if q, _ := f.scanner.slskdLimits(context.Background()); q != 30*time.Minute {
		t.Errorf("no setting: queue limit %s, want 30m", q)
	}
	for v, want := range map[string]time.Duration{"5": 5 * time.Minute, "1440": 24 * time.Hour, "90": 90 * time.Minute} {
		f.setQueueStall(t, v)
		if q, _ := f.scanner.slskdLimits(context.Background()); q != want {
			t.Errorf("setting %q: queue limit %s, want %s", v, q, want)
		}
	}
}

// The setting does not touch the no bytes limit of a transfer that is moving.
func TestSlskdQueueStall_SettingDoesNotChangeTheBytesLimit(t *testing.T) {
	f := newSlskdPollFixture(t)
	f.setQueueStall(t, "600")
	dl := f.start(t, slskdGrabOpts{guid: "slskd:bytes"})
	id := f.batchID(dl)
	f.fake.SetFile(id, 0, slskdtest.InProgress, 10)
	f.poll()
	f.now = f.now.Add(11 * time.Minute)
	f.poll()
	if got := f.get(t, dl.ID); got.Status != models.StateFailed || !strings.Contains(got.ErrorMessage, "stopped moving for 10 minutes") {
		t.Errorf("status %q message %q", got.Status, got.ErrorMessage)
	}
}

// Read each poll cycle, so a changed setting applies to downloads already waiting.
func TestSlskdQueueStall_ChangeAppliesToWaitingDownloads(t *testing.T) {
	f := newSlskdPollFixture(t)
	f.setQueueStall(t, "600")
	dl := f.start(t, slskdGrabOpts{guid: "slskd:change"})
	f.poll()
	f.now = f.now.Add(20 * time.Minute)
	f.poll()
	if got := f.get(t, dl.ID); got.Status != models.StateDownloading {
		t.Fatalf("status %q under a 600 minute limit", got.Status)
	}
	f.setQueueStall(t, "10")
	f.poll()
	if got := f.get(t, dl.ID); got.Status != models.StateFailed {
		t.Errorf("status %q, want failed once the limit dropped to 10 minutes", got.Status)
	}
}

// #4607 (b): slskd retries a failed transfer itself and shows it as queued
// between attempts (DownloadService keeps Queued, Locally until the attempts are
// used up), so the states a retry passes through never fail the download, and
// only a final state does, with the files taken back.
func TestSlskdPoll_RetryStatesAreWaitedOutAndFinalStatesFail(t *testing.T) {
	waiting := []string{"Queued, Locally", slskdtest.Queued, slskdtest.Starting, "Requested", slskdtest.InProgress}
	final := []string{slskdtest.Errored, slskdtest.TimedOut, slskdtest.Rejected, slskdtest.Cancelled}

	f := newSlskdPollFixture(t)
	dl := f.start(t, slskdGrabOpts{guid: "slskd:retry"})
	id := f.batchID(dl)
	for _, st := range waiting {
		f.fake.SetAll(id, st, 5)
		f.poll()
		if got := f.get(t, dl.ID); got.Status == models.StateFailed {
			t.Fatalf("state %q failed the download", st)
		}
		if f.fake.Count("DELETE ") != 0 {
			t.Fatalf("state %q cancelled the transfers", st)
		}
	}
	for _, st := range final {
		f := newSlskdPollFixture(t)
		dl := f.start(t, slskdGrabOpts{guid: "slskd:final" + strings.ReplaceAll(st, ", ", "")})
		f.fake.SetAll(f.batchID(dl), st, 5)
		f.poll()
		if got := f.get(t, dl.ID); got.Status != models.StateFailed {
			t.Errorf("final state %q: status %q, want failed", st, got.Status)
		}
		if f.fake.Count("DELETE ") != 1 {
			t.Errorf("final state %q: DELETE calls %d, want the transfer taken back", st, f.fake.Count("DELETE "))
		}
	}
}
