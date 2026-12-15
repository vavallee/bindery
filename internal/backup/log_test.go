package backup

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
)

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func wantLines(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("log lacks %q:\n%s", w, got)
		}
	}
}

func TestRunLog_WriteRotateAndSkip(t *testing.T) {
	s, _ := testSchedule(t, fakeSettings{SettingSchedule: ScheduleDaily, SettingKeep: "1"})
	s.freeSpace = func(string) (int64, bool) { return 0, false }
	seed(t, s, "bindery_20260101_000000__scheduled.db")
	logs := captureLog(t)

	s.Run(context.Background())
	s.Run(context.Background())

	wantLines(t, logs.String(), `msg="backup started" path=`, `msg="backup created"`, "size=", "duration_ms=",
		`msg="old scheduled backup removed" file=bindery_20260101_000000__scheduled.db`,
		`msg="scheduled backup skipped" reason="not due yet"`)
}

func TestRunLog_Failure(t *testing.T) {
	s, _ := testSchedule(t, fakeSettings{SettingSchedule: ScheduleDaily})
	if err := os.WriteFile(s.store.Dir(), []byte("a file where the folder goes"), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := captureLog(t)

	_, err := s.store.Create(context.Background(), "")
	if err == nil {
		t.Fatal("expected a failure")
	}
	wantLines(t, logs.String(), `level=ERROR msg="backup failed" path=`, "error=")
}

func TestRunLog_PartialFileRemoved(t *testing.T) {
	s, _ := testSchedule(t, fakeSettings{SettingSchedule: ScheduleDaily})
	s.freeSpace = func(string) (int64, bool) { return 0, false }
	seed(t, s, "bindery_20260101_000000__scheduled.db.tmp")
	logs := captureLog(t)

	s.Run(context.Background())

	wantLines(t, logs.String(), `msg="partial scheduled backup removed" path=`, "__scheduled.db.tmp")
}
