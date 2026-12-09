package scheduler

import (
	"log/slog"
	"time"
)

// defaultSearchInterval is the fallback wanted-book search cadence used when
// the "search.interval" DB setting is absent or invalid. Typed as a
// time.Duration (not a string) so the unset-path default and the
// invalid-value fallback can never diverge — both derive from this constant.
const defaultSearchInterval = 12 * time.Hour

// minSearchInterval and maxSearchInterval mirror the bounds the API validator
// enforces for the "search.interval" setting (see
// internal/api/settings_handler.go::validateSettingValue, SettingSearchInterval
// case). A value can still reach the DB out-of-band (e.g. direct DB edit) past
// the API, so the scheduler re-checks the same bounds and falls back to the
// default rather than honouring an absurd cadence.
const (
	minSearchInterval = time.Hour
	maxSearchInterval = 168 * time.Hour
)

// defaultHardcoverSyncInterval is the fallback Hardcover import-list sync
// cadence used when the "hardcover.sync_interval" DB setting is absent or
// invalid. 24h is the literal the job was registered with before the setting
// existed (#1848), so an install that never touches the setting keeps its
// previous behaviour.
const defaultHardcoverSyncInterval = 24 * time.Hour

// minHardcoverSyncInterval and maxHardcoverSyncInterval mirror the bounds the
// API validator enforces for "hardcover.sync_interval" (see
// internal/api/settings_handler.go::validateSettingValue,
// SettingHardcoverSyncInterval case) — the same [1h, 168h] window as the
// wanted-book search interval, re-checked here for values that reached the DB
// out-of-band.
const (
	minHardcoverSyncInterval = time.Hour
	maxHardcoverSyncInterval = 168 * time.Hour
)

// defaultLibraryScanInterval is the fallback library scan cadence used when the
// "library.scan_interval" DB setting is absent or invalid. 6h is the literal the
// scan-library job was registered with before the setting existed (#3692), so an
// install that never touches the setting keeps its previous behaviour.
const defaultLibraryScanInterval = 6 * time.Hour

// minLibraryScanInterval and maxLibraryScanInterval mirror the bounds the API
// validator enforces for "library.scan_interval" (see
// internal/api/settings_handler.go::validateSettingValue,
// SettingLibraryScanInterval case), re-checked here for values that reached the
// DB out-of-band. The floor is 15m: a scan walks every library root, and the
// cron chain skips a run while the previous one is still going, so a faster
// setting would only keep a big library permanently scanning.
const (
	minLibraryScanInterval = 15 * time.Minute
	maxLibraryScanInterval = 168 * time.Hour
)

// resolveLibraryScanInterval reads the "library.scan_interval" DB setting and
// returns the library scan cadence, with the same unset/invalid/out-of-bounds
// fallback rules as resolveSearchInterval (#3692).
func (s *Scheduler) resolveLibraryScanInterval() time.Duration {
	return s.resolveInterval("library.scan_interval", defaultLibraryScanInterval, minLibraryScanInterval, maxLibraryScanInterval)
}

// resolveSearchInterval reads the "search.interval" DB setting and returns the
// wanted-book search cadence. It falls back to defaultSearchInterval (logging a
// WARN) when the setting is unset/empty, unparseable, or outside the
// [minSearchInterval, maxSearchInterval] bounds enforced by the API validator.
func (s *Scheduler) resolveSearchInterval() time.Duration {
	return s.resolveInterval("search.interval", defaultSearchInterval, minSearchInterval, maxSearchInterval)
}

// resolveHardcoverSyncInterval reads the "hardcover.sync_interval" DB setting
// and returns the Hardcover import-list sync cadence, with the same
// unset/invalid/out-of-bounds fallback rules as resolveSearchInterval (#1848).
func (s *Scheduler) resolveHardcoverSyncInterval() time.Duration {
	return s.resolveInterval("hardcover.sync_interval", defaultHardcoverSyncInterval, minHardcoverSyncInterval, maxHardcoverSyncInterval)
}

// resolveInterval is the shared body behind every DB-backed cron cadence: read
// key, fall back to def when unset/empty/unparseable, and clamp to [min, max]
// by falling back rather than honouring an absurd cadence. Kept in one place so
// a new interval setting can never drift from the established semantics.
func (s *Scheduler) resolveInterval(key string, def, minInterval, maxInterval time.Duration) time.Duration {
	if s.settings == nil {
		return def
	}
	v, _ := s.settings.Get(s.ctx(), key)
	if v == nil || v.Value == "" {
		return def
	}
	d, err := time.ParseDuration(v.Value)
	if err != nil || d < minInterval || d > maxInterval {
		slog.Warn("scheduler: invalid interval setting, falling back to default",
			"setting", key, "value", v.Value, "default", def)
		return def
	}
	return d
}
