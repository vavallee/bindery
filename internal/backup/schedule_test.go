package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

type fakeSettings map[string]string

func (f fakeSettings) Get(_ context.Context, key string) (*models.Setting, error) {
	v, ok := f[key]
	if !ok {
		return nil, nil
	}
	return &models.Setting{Key: key, Value: v}, nil
}

var testNow = time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)

func testSchedule(t *testing.T, settings fakeSettings) (*Schedule, *time.Time) {
	t.Helper()
	store, _ := testStore(t)
	s := NewSchedule(store, settings)
	now := testNow
	s.now = func() time.Time { return now }
	return s, &now
}

func seed(t *testing.T, s *Schedule, names ...string) {
	t.Helper()
	if err := os.MkdirAll(s.store.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(s.store.Dir(), n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func files(t *testing.T, s *Schedule) []string {
	t.Helper()
	entries, err := os.ReadDir(s.store.Dir())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestRun_OffByDefault(t *testing.T) {
	for _, value := range []string{"", "off", "hourly"} {
		s, _ := testSchedule(t, fakeSettings{SettingSchedule: value})
		s.Run(context.Background())
		if got := files(t, s); len(got) != 0 {
			t.Errorf("schedule %q: wrote %v", value, got)
		}
		if enabled, _ := s.Status(context.Background()); enabled {
			t.Errorf("schedule %q: reported as enabled", value)
		}
	}
}

func TestRun_DueByCadence(t *testing.T) {
	for _, tc := range []struct {
		schedule string
		every    time.Duration
	}{{ScheduleDaily, 24 * time.Hour}, {ScheduleWeekly, 7 * 24 * time.Hour}} {
		s, now := testSchedule(t, fakeSettings{SettingSchedule: tc.schedule})
		ctx := context.Background()
		s.Run(ctx)
		*now = testNow.Add(tc.every - time.Hour)
		s.Run(ctx)
		if got := files(t, s); len(got) != 1 {
			t.Fatalf("%s: before the interval: %v", tc.schedule, got)
		}
		// The hourly tick lands a few seconds short of a whole interval.
		*now = testNow.Add(tc.every - 5*time.Second)
		s.Run(ctx)
		want := []string{
			"bindery_20260320_120000__scheduled.db",
			"bindery_" + now.Format(timestampLayout) + "__scheduled.db",
		}
		if got := files(t, s); !slices.Equal(got, want) {
			t.Fatalf("%s: files = %v, want %v", tc.schedule, got, want)
		}
	}
}

// A file dated in the future (the clock was moved back) must neither make every
// tick take a backup nor push the real ones out of rotation.
func TestRun_FutureDatedFile(t *testing.T) {
	s, now := testSchedule(t, fakeSettings{SettingSchedule: ScheduleDaily, SettingKeep: "2"})
	seed(t, s,
		"bindery_20260318_120000__scheduled.db",
		"bindery_20260319_120000__scheduled.db",
		"bindery_20270101_000000__scheduled.db",
	)
	ctx := context.Background()
	s.Run(ctx)
	*now = testNow.Add(time.Hour)
	s.Run(ctx)

	want := []string{
		"bindery_20260319_120000__scheduled.db",
		"bindery_20260320_120000__scheduled.db",
		"bindery_20270101_000000__scheduled.db",
	}
	if got := files(t, s); !slices.Equal(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
}

type failingKeep struct{ fakeSettings }

func (f failingKeep) Get(ctx context.Context, key string) (*models.Setting, error) {
	if key == SettingKeep {
		return nil, errors.New("database is locked")
	}
	return f.fakeSettings.Get(ctx, key)
}

// A keep value that cannot be read must not be taken for the default of seven.
func TestRun_UnreadableKeepDeletesNothing(t *testing.T) {
	settings := fakeSettings{SettingSchedule: ScheduleDaily, SettingKeep: "30"}
	s, now := testSchedule(t, settings)
	s.settings = failingKeep{settings}
	var old []string
	for day := 1; day <= 9; day++ {
		old = append(old, fmt.Sprintf("bindery_202603%02d_120000__scheduled.db", day))
	}
	seed(t, s, old...)
	ctx := context.Background()

	s.Run(ctx)
	// The next tick has nothing to write, and the failure must still show.
	*now = testNow.Add(time.Hour)
	s.Run(ctx)

	want := append(slices.Clone(old), "bindery_20260320_120000__scheduled.db")
	if got := files(t, s); !slices.Equal(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
	if _, failure := s.Status(ctx); !strings.Contains(failure, "old backups were not removed") {
		t.Fatalf("failure = %q", failure)
	}

	s.settings = settings
	*now = testNow.Add(24 * time.Hour)
	s.Run(ctx)
	if _, failure := s.Status(ctx); failure != "" {
		t.Fatalf("a good rotation must clear the failure, got %q", failure)
	}
}

func TestRun_RotatesOnlyScheduledBackups(t *testing.T) {
	s, _ := testSchedule(t, fakeSettings{SettingSchedule: ScheduleDaily, SettingKeep: "3"})
	kept := []string{
		"bindery_20200101_000000.db",                // manual
		"bindery_20200101_000000_scheduled.db",      // manual, labelled "scheduled"
		"bindery_20200101_000000_pre-fk-cleanup.db", // safety
		"bindery_20200101_000000_pre-upgrade.db",    // manual
		"bindery_mine__scheduled.db",                // renamed by hand
		"bindery_20200101_000000__scheduled.db.bak", // not ours
	}
	seed(t, s, kept...)
	seed(t, s,
		"bindery_20260101_000000__scheduled.db",
		"bindery_20260102_000000__scheduled.db",
		"bindery_20260103_000000__scheduled.db",
		"bindery_20260104_000000__scheduled.db",
		"bindery_20260105_000000__scheduled.db.tmp", // left by a crash
	)

	s.Run(context.Background())

	want := append(slices.Clone(kept),
		"bindery_20260103_000000__scheduled.db",
		"bindery_20260104_000000__scheduled.db",
		"bindery_20260320_120000__scheduled.db",
	)
	slices.Sort(want)
	if got := files(t, s); !slices.Equal(got, want) {
		t.Fatalf("files = %v\nwant %v", got, want)
	}
}

func TestRun_NoSpaceKeepsOldBackupsAndReports(t *testing.T) {
	settings := fakeSettings{SettingSchedule: ScheduleDaily, SettingKeep: "1"}
	s, _ := testSchedule(t, settings)
	old := []string{"bindery_20260101_000000__scheduled.db", "bindery_20260102_000000__scheduled.db"}
	seed(t, s, old...)
	s.freeSpace = func(string) (int64, bool) { return 1 << 20, true }
	ctx := context.Background()

	s.Run(ctx)

	if got := files(t, s); !slices.Equal(got, old) {
		t.Fatalf("files = %v, want %v", got, old)
	}
	if _, failure := s.Status(ctx); !strings.Contains(failure, "not enough free space") {
		t.Fatalf("failure = %q", failure)
	}

	s.freeSpace = func(string) (int64, bool) { return 0, false }
	s.Run(ctx)
	if _, failure := s.Status(ctx); failure != "" {
		t.Fatalf("a good run must clear the failure, got %q", failure)
	}
}

func TestRun_WriteFailureIsReported(t *testing.T) {
	s, _ := testSchedule(t, fakeSettings{SettingSchedule: ScheduleDaily})
	if err := os.WriteFile(s.store.Dir(), []byte("a file where the folder goes"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Run(context.Background())
	if _, failure := s.Status(context.Background()); failure == "" {
		t.Fatal("expected a failure")
	}
}
