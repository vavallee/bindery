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

	mu sync.Mutex
	// failure is why the last due backup was not written. pruneFailure is why
	// old backups were not removed, and stays until a rotation succeeds.
	failure      string
	pruneFailure string
}

// NewSchedule returns a Schedule writing through store.
func NewSchedule(store *Store, settings SettingsReader) *Schedule {
	return &Schedule{store: store, settings: settings, now: time.Now, freeSpace: freeSpace}
}

func (s *Schedule) setting(ctx context.Context, key string) (string, error) {
	v, err := s.settings.Get(ctx, key)
	if err != nil {
		return "", fmt.Errorf("read setting %s: %w", key, err)
	}
	if v == nil {
		return "", nil
	}
	return v.Value, nil
}

// interval is the configured cadence, or 0 when scheduled backups are off,
// which any value other than daily or weekly means.
func (s *Schedule) interval(ctx context.Context) (time.Duration, error) {
	value, err := s.setting(ctx, SettingSchedule)
	switch value {
	case ScheduleDaily:
		return 24 * time.Hour, err
	case ScheduleWeekly:
		return 7 * 24 * time.Hour, err
	}
	return 0, err
}

// keep is how many scheduled backups to hold on to. Only an unset or invalid
// value means the default: a value that could not be read is an error, so that
// nothing is deleted on a guess.
func (s *Schedule) keep(ctx context.Context) (int, error) {
	value, err := s.setting(ctx, SettingKeep)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 || n > MaxKeep {
		return DefaultKeep, nil
	}
	return n, nil
}

// Status reports whether scheduled backups are on and, if the last attempt to
// write or rotate them failed, why. The failure is held in memory: after a
// restart the run at startup tries again.
func (s *Schedule) Status(ctx context.Context) (enabled bool, failure string) {
	if every, err := s.interval(ctx); err != nil || every == 0 {
		return false, ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure != "" {
		return true, s.failure
	}
	return true, s.pruneFailure
}

// record stores the outcome of a write or a rotation in field.
func (s *Schedule) record(field *string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	*field = ""
	if err != nil {
		*field = err.Error()
	}
}

// Run takes a backup if one is due and then removes the scheduled backups past
// the number to keep. Nothing is removed unless the new backup was written, so
// a run that keeps failing never eats into the backups already there.
func (s *Schedule) Run(ctx context.Context) {
	if !s.running.TryLock() {
		slog.Debug("scheduled backup skipped", "reason", "one is already running")
		return
	}
	defer s.running.Unlock()

	every, err := s.interval(ctx)
	if err != nil {
		slog.Warn("scheduled backup skipped", "error", err)
		return
	}
	if every == 0 {
		slog.Debug("scheduled backup skipped", "reason", "scheduled backups are off")
		s.record(&s.failure, nil)
		s.record(&s.pruneFailure, nil)
		return
	}
	if err := s.run(ctx, every); err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return // shutting down
		}
		slog.Error("scheduled backup failed", "error", err)
		s.record(&s.failure, err)
		return
	}
	s.record(&s.failure, nil)
}

// run writes the backup that is due, if any. Its error is about writing; what
// goes wrong with rotation afterwards is recorded separately.
func (s *Schedule) run(ctx context.Context, every time.Duration) error {
	names, err := s.scheduled()
	if err != nil {
		return err
	}
	now := s.now().UTC()
	if !due(names, now, every) {
		slog.Debug("scheduled backup skipped", "reason", "not due yet")
		return nil
	}

	s.removeStaleTemp()
	if err := s.checkSpace(); err != nil {
		return err
	}
	// Read before writing: the copy takes long enough for a later read to fail.
	keep, keepErr := s.keep(ctx)
	snap, err := s.store.write(ctx, now, "bindery_"+now.Format(timestampLayout)+scheduledMarker)
	if err != nil {
		return err
	}
	if keepErr == nil {
		keepErr = s.rotate(snap.Name, now, keep)
	}
	if keepErr != nil {
		slog.Error("old scheduled backups were not removed", "error", keepErr)
		keepErr = fmt.Errorf("old backups were not removed: %w", keepErr)
	}
	s.record(&s.pruneFailure, keepErr)
	return nil
}

// stamp is the time in a scheduled backup's name. ok is false for a name that
// has none, and for one dated more than an hour ahead of now (the clock was
// moved back): such a file takes no part in deciding what is due or what goes.
func stamp(name string, now time.Time) (at time.Time, ok bool) {
	m := scheduledNameRe.FindStringSubmatch(name)
	if m == nil {
		return time.Time{}, false
	}
	at, err := time.Parse(timestampLayout, m[1])
	return at, err == nil && !at.After(now.Add(time.Hour))
}

// due reports whether another backup is owed. names is sorted oldest first.
func due(names []string, now time.Time, every time.Duration) bool {
	for _, name := range slices.Backward(names) {
		if last, ok := stamp(name, now); ok {
			return now.Sub(last) >= every-dueSlack
		}
	}
	return true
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
// fresh, which is never deleted. Files dated in the future are neither counted
// nor deleted.
func (s *Schedule) rotate(fresh string, now time.Time, keep int) error {
	names, err := s.scheduled()
	if err != nil {
		return err
	}
	names = slices.DeleteFunc(names, func(n string) bool {
		_, ok := stamp(n, now)
		return n == fresh || !ok
	})
	var errs []error
	for i := 0; i < len(names)-(keep-1); i++ {
		path := filepath.Join(s.store.Dir(), names[i])
		var size int64
		if info, err := os.Stat(path); err == nil {
			size = info.Size()
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("remove old backup: %w", err))
			continue
		}
		slog.Info("old scheduled backup removed", "file", names[i], "path", path, "size", size)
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
		if err := os.Remove(m); err == nil {
			slog.Info("partial scheduled backup removed", "path", m)
		}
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
