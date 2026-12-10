package backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// Settings keys and values for scheduled backups.
const (
	SettingSchedule = "backup.schedule"
	SettingKeep     = "backup.keep"

	ScheduleOff    = "off"
	ScheduleDaily  = "daily"
	ScheduleWeekly = "weekly"

	// DefaultKeep is how many scheduled backups are kept when backup.keep is
	// unset, and MaxKeep the largest value accepted.
	DefaultKeep = 7
	MaxKeep     = 365
)

const (
	// scheduledMarker ends the name of every scheduled backup. The doubled
	// underscore is what makes rotation safe: a label typed for a manual
	// backup has its separator runs collapsed and its ends trimmed, so no
	// manual or safety backup can carry it, not even one labelled "scheduled".
	scheduledMarker = "__scheduled.db"

	// dueSlack lets the hourly tick that lands a little under a whole interval
	// after the last backup count as due, so the time of day does not creep an
	// hour later every run.
	dueSlack = 30 * time.Minute

	// spaceMargin is left free on the backup filesystem on top of the copy.
	spaceMargin = 64 << 20
)

var scheduledNameRe = regexp.MustCompile(`^bindery_(\d{8}_\d{6})__scheduled\.db$`)

// SettingsReader is the part of the settings repo the schedule needs.
type SettingsReader interface {
	Get(ctx context.Context, key string) (*models.Setting, error)
}

// Schedule takes the scheduled backups and rotates them. The settings are read
// on every run, so a change applies without a restart. When the last backup was
// made is read from the file names, so a restart neither loses nor repeats one.
type Schedule struct {
	store    *Store
	settings SettingsReader
	now      func() time.Time
	// freeSpace reports the bytes free under a directory, and false where
	// that cannot be measured.
	freeSpace func(dir string) (int64, bool)

	running sync.Mutex

	mu      sync.Mutex
	failure string
}

// NewSchedule returns a Schedule writing through store.
func NewSchedule(store *Store, settings SettingsReader) *Schedule {
	return &Schedule{store: store, settings: settings, now: time.Now, freeSpace: freeSpace}
}

func (s *Schedule) setting(ctx context.Context, key string) string {
	v, err := s.settings.Get(ctx, key)
	if err != nil || v == nil {
		return ""
	}
	return v.Value
}

// interval is the configured cadence, or 0 when scheduled backups are off,
// which any value other than daily or weekly means.
func (s *Schedule) interval(ctx context.Context) time.Duration {
	switch s.setting(ctx, SettingSchedule) {
	case ScheduleDaily:
		return 24 * time.Hour
	case ScheduleWeekly:
		return 7 * 24 * time.Hour
	}
	return 0
}

func (s *Schedule) keep(ctx context.Context) int {
	n, err := strconv.Atoi(s.setting(ctx, SettingKeep))
	if err != nil || n < 1 || n > MaxKeep {
		return DefaultKeep
	}
	return n
}

// Status reports whether scheduled backups are on and, if the last attempt
// failed, why. The failure is held in memory: after a restart the run at
// startup tries again.
func (s *Schedule) Status(ctx context.Context) (enabled bool, failure string) {
	if s.interval(ctx) == 0 {
		return false, ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return true, s.failure
}

func (s *Schedule) setFailure(msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failure = msg
}

// Run takes a backup if one is due and then removes the scheduled backups past
// the number to keep. Nothing is removed unless the new backup was written, so
// a run that keeps failing never eats into the backups already there.
func (s *Schedule) Run(ctx context.Context) {
	if !s.running.TryLock() {
		return
	}
	defer s.running.Unlock()

	every := s.interval(ctx)
	if every == 0 {
		s.setFailure("")
		return
	}
	if err := s.run(ctx, every); err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return // shutting down
		}
		slog.Error("scheduled backup failed", "error", err)
		s.setFailure(err.Error())
		return
	}
	s.setFailure("")
}

func (s *Schedule) run(ctx context.Context, every time.Duration) error {
	names, err := s.scheduled()
	if err != nil {
		return err
	}
	now := s.now().UTC()
	if len(names) > 0 && !due(names[len(names)-1], now, every) {
		return nil
	}

	s.removeStaleTemp()
	if err := s.checkSpace(); err != nil {
		return err
	}
	snap, err := s.store.write(ctx, now, "bindery_"+now.Format(timestampLayout)+scheduledMarker)
	if err != nil {
		return err
	}
	return s.rotate(snap.Name, s.keep(ctx))
}

// due reports whether another backup is owed after the one named newest. A
// stamp well in the future (the clock was moved back) is not a reason to stop
// backing up until the clock catches up.
func due(newest string, now time.Time, every time.Duration) bool {
	m := scheduledNameRe.FindStringSubmatch(newest)
	if m == nil {
		return true
	}
	last, err := time.Parse(timestampLayout, m[1])
	if err != nil {
		return true
	}
	age := now.Sub(last)
	return age >= every-dueSlack || age < -time.Hour
}

// scheduled lists the scheduled backups, oldest first.
func (s *Schedule) scheduled() ([]string, error) {
	entries, err := os.ReadDir(s.store.Dir())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read backup directory: %w", err)
	}
	var names []string
	for _, e := range entries { // ReadDir sorts by name, so by timestamp
		if e.Type().IsRegular() && scheduledNameRe.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// rotate deletes the oldest scheduled backups until keep remain, counting
// fresh, which is never deleted whatever its name sorts as.
func (s *Schedule) rotate(fresh string, keep int) error {
	names, err := s.scheduled()
	if err != nil {
		return err
	}
	names = slices.DeleteFunc(names, func(n string) bool { return n == fresh })
	var errs []error
	for i := 0; i < len(names)-(keep-1); i++ {
		if err := os.Remove(filepath.Join(s.store.Dir(), names[i])); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("remove old backup: %w", err))
			continue
		}
		slog.Info("old scheduled backup removed", "file", names[i])
	}
	return errors.Join(errs...)
}

// removeStaleTemp drops the partial files a scheduled run left behind when the
// process died during the copy. They can be as large as the database.
func (s *Schedule) removeStaleTemp() {
	matches, err := filepath.Glob(filepath.Join(s.store.Dir(), "bindery_*"+scheduledMarker+".tmp"))
	if err != nil {
		return
	}
	for _, m := range matches {
		_ = os.Remove(m)
	}
}

// checkSpace refuses to start a copy that cannot fit. The database usually sits
// on the same filesystem as the backups, so filling it with a partial copy
// would fail the application's own writes for as long as the copy ran. The
// database plus its WAL is the most the copy can need.
func (s *Schedule) checkSpace() error {
	var need int64
	for _, p := range []string{s.store.dbPath, s.store.dbPath + "-wal"} {
		if fi, err := os.Stat(p); err == nil {
			need += fi.Size()
		}
	}
	if need == 0 {
		return nil
	}
	dir := s.store.Dir()
	if _, err := os.Stat(dir); err != nil {
		dir = s.store.dataDir
	}
	free, ok := s.freeSpace(dir)
	if !ok || free >= need+spaceMargin {
		return nil
	}
	return fmt.Errorf("not enough free space for a backup: %d MiB free, %d MiB needed", free>>20, (need+spaceMargin)>>20)
}
