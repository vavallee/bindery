package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"
)

// RestorePendingMetaSuffix names the note the restore handler writes beside the
// staged file: which backup it came from and when it was staged. A restore
// staged by hand has no note, so it has no age limit, because the operator who
// copied the file in is about to start Bindery; the staged file's own
// modification time says nothing there, since moving a file keeps it.
const RestorePendingMetaSuffix = ".restore-pending.meta"

func pendingMetaPath(dbPath string) string { return dbPath + RestorePendingMetaSuffix }

// pendingMeta ties the note to the file it describes by the file's size and
// modification time, so a note left behind by an earlier staging (the file was
// removed by hand, a crash came before the note was) is ignored when a
// different file is staged later.
type pendingMeta struct {
	Source      string    `json:"source"`
	StagedAt    time.Time `json:"stagedAt"`
	Size        int64     `json:"size"`
	ModUnixNano int64     `json:"modUnixNano"`
}

// futureNoteProblem is why a note dated beyond futureStagedSkew is not applied.
const futureNoteProblem = "the note says it was staged in the future (the clock was ahead when it was staged), so its age is unknown; the next start refuses it"

// PendingRestore describes a staged restore.
type PendingRestore struct {
	// Source is the backup the restore came from, empty for a file staged by hand.
	Source string
	// StagedAt is when the API staged it, or the file's modification time when
	// it was staged by hand.
	StagedAt time.Time
	// ExpiresAt is when the next start stops applying it; zero for a file
	// staged by hand, which does not expire.
	ExpiresAt time.Time
	SizeBytes int64
	// SchemaVersion is MAX(version) of the staged file, 0 when it cannot be read.
	SchemaVersion int
	// KnownSchemaVersion is the newest migration this build has.
	KnownSchemaVersion int
	// Problem says why the next start would refuse the file, empty when it would apply it.
	Problem string
}

// WritePendingRestoreMeta records where the file staged at PendingRestorePath
// came from. Call it after the staged file is renamed into place: it binds the
// note to that file's size and modification time. A crash between the rename and
// the note leaves a file with no note, which does not expire, the safe way round.
func WritePendingRestoreMeta(dbPath, source string, stagedAt time.Time) error {
	info, err := os.Stat(PendingRestorePath(dbPath))
	if err != nil {
		return fmt.Errorf("write pending restore note: %w", err)
	}
	raw, err := json.Marshal(pendingMeta{Source: source, StagedAt: stagedAt.UTC(), Size: info.Size(), ModUnixNano: info.ModTime().UnixNano()})
	if err != nil {
		return err
	}
	tmp := pendingMetaPath(dbPath) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("write pending restore note: %w", err)
	}
	if err := os.Rename(tmp, pendingMetaPath(dbPath)); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write pending restore note: %w", err)
	}
	return nil
}

// bindingTimeTolerance is how far the staged file's modification time may
// drift from the note's binding before the note is taken to describe a
// different file. Network file systems (NFS, SMB) round modification times,
// so an exact match is too strict there; two seconds covers the coarsest
// common granularity (SMB) without letting a stale note bind to a file
// staged later.
const bindingTimeTolerance = 2 * time.Second

// futureStagedSkew is how far ahead of this host's clock a note's staging time
// may be before the note is not believed. Staging and starting normally happen
// on one host, so a small lead is ordinary clock noise and is kept as written:
// the expiry is then fixed at StagedAt plus MaxPendingRestoreAge and never
// moves. A larger lead means the clock was wrong when the file was staged. The
// seven days cannot be counted from a date that has not happened, and counting
// them from "now" on every read would never reach seven days, so the note is
// refused instead.
const futureStagedSkew = 5 * time.Minute

// pendingNow is the clock the pending restore rules read; tests replace it.
var pendingNow = time.Now

func warnf(on bool, msg string, args ...any) {
	if on {
		slog.Warn(msg, args...)
	}
}

// noteState says what readPendingMeta found.
type noteState int

const (
	// noteAbsent: no note, or one that cannot be read.
	noteAbsent noteState = iota
	// noteMismatch: a note that describes a different file.
	noteMismatch
	// noteFuture: the note is bound to this file but dated beyond the skew limit.
	noteFuture
	// noteBound: the note describes this file and its time can be trusted.
	noteBound
)

// readPendingMeta returns the note for the staged file described by info and
// what it found. Only noteBound carries a usable note. When the size matches
// but the modification time only matches within rounding tolerance, the file's
// own modification time is used for the expiry instead of the note's timestamp.
// warn says whether to log why a note was skipped: the start does, the
// status read, which the web page polls, does not.
// A staging time more than futureStagedSkew ahead of the clock is noteFuture,
// and the caller must not apply the file.
func readPendingMeta(dbPath string, info os.FileInfo, warn bool) (pendingMeta, noteState) {
	raw, err := os.ReadFile(pendingMetaPath(dbPath)) // #nosec G304 -- derived from the database path
	if err != nil {
		return pendingMeta{}, noteAbsent
	}
	var m pendingMeta
	if json.Unmarshal(raw, &m) != nil || m.StagedAt.IsZero() {
		return pendingMeta{}, noteAbsent
	}
	if m.Size != info.Size() {
		warnf(warn, "ignoring the pending restore note: it describes a file of a different size",
			"path", pendingMetaPath(dbPath), "note_bytes", m.Size, "file_bytes", info.Size())
		return pendingMeta{}, noteMismatch
	}
	drift := info.ModTime().UnixNano() - m.ModUnixNano
	if drift < 0 {
		drift = -drift
	}
	switch {
	case drift == 0:
		// Exact binding: trust the note's timestamp.
	case drift <= bindingTimeTolerance.Nanoseconds():
		// Same file, rounded timestamp: fall back to the file's own
		// modification time for the expiry.
		m.StagedAt = info.ModTime()
	default:
		warnf(warn, "ignoring the pending restore note: the file's modification time differs from the note by more than the rounding tolerance",
			"path", pendingMetaPath(dbPath), "drift", time.Duration(drift).String(), "tolerance", bindingTimeTolerance.String())
		return pendingMeta{}, noteMismatch
	}
	if ahead := m.StagedAt.Sub(pendingNow()); ahead > futureStagedSkew {
		warnf(warn, "the pending restore note is dated in the future, so its age cannot be trusted",
			"path", pendingMetaPath(dbPath), "staged_at", m.StagedAt.UTC().Format(time.RFC3339), "ahead", ahead.Round(time.Second).String(), "skew_limit", futureStagedSkew.String())
		return m, noteFuture
	}
	return m, noteBound
}

// StatPendingRestore reports the restore waiting for the next start, or nil
// when there is none. It reads the staged file's schema version but does not
// run the full integrity check; the next start does.
func StatPendingRestore(dbPath string) (*PendingRestore, error) {
	info, err := os.Stat(PendingRestorePath(dbPath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	p := &PendingRestore{StagedAt: info.ModTime(), SizeBytes: info.Size()}
	futureNote := false
	switch m, st := readPendingMeta(dbPath, info, false); st {
	case noteBound:
		p.Source, p.StagedAt, p.ExpiresAt = m.Source, m.StagedAt, m.StagedAt.Add(MaxPendingRestoreAge)
	case noteFuture:
		p.Source, futureNote = m.Source, true
	}
	known, err := KnownSchemaVersion()
	if err != nil {
		return nil, err
	}
	p.KnownSchemaVersion = known
	v, verr := SchemaVersionOf(context.Background(), PendingRestorePath(dbPath))
	switch {
	case verr != nil:
		p.Problem = verr.Error()
	case v > known:
		p.SchemaVersion = v
		p.Problem = (&NewerSchemaError{Found: v, Known: known}).Error()
	default:
		p.SchemaVersion = v
	}
	if futureNote {
		p.Problem = futureNoteProblem
	}
	if p.Problem == "" {
		if walErr := stagedWALError(PendingRestorePath(dbPath)); walErr != nil {
			p.Problem = walErr.Error()
		}
	}
	if p.Problem == "" && !p.ExpiresAt.IsZero() && pendingNow().After(p.ExpiresAt) {
		p.Problem = "staged more than " + MaxPendingRestoreAge.String() + " ago"
	}
	return p, nil
}

// CancelPendingRestore removes the staged file, its note and the log beside it.
// It reports whether there was one. With no staged file, a log left behind is
// set aside (ParkPendingRestoreLog) and false is returned.
func CancelPendingRestore(dbPath string) (bool, error) {
	err := os.Remove(PendingRestorePath(dbPath))
	_ = os.Remove(pendingMetaPath(dbPath))
	if errors.Is(err, os.ErrNotExist) {
		// Nothing was staged; a log left behind is set aside, not deleted.
		if parkErr := ParkPendingRestoreLog(dbPath); parkErr != nil {
			return false, parkErr
		}
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// The log belongs to the file that was just discarded.
	for _, sfx := range []string{"-wal", "-shm"} {
		if rmErr := os.Remove(PendingRestorePath(dbPath) + sfx); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return true, rmErr
		}
	}
	return true, nil
}
