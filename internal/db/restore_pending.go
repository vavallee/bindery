package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// readPendingMeta returns the note for the staged file described by info, or
// false when there is none or it describes a different file.
func readPendingMeta(dbPath string, info os.FileInfo) (pendingMeta, bool) {
	raw, err := os.ReadFile(pendingMetaPath(dbPath)) // #nosec G304 -- derived from the database path
	if err != nil {
		return pendingMeta{}, false
	}
	var m pendingMeta
	if json.Unmarshal(raw, &m) != nil || m.StagedAt.IsZero() ||
		m.Size != info.Size() || m.ModUnixNano != info.ModTime().UnixNano() {
		return pendingMeta{}, false
	}
	return m, true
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
	if m, ok := readPendingMeta(dbPath, info); ok {
		p.Source, p.StagedAt, p.ExpiresAt = m.Source, m.StagedAt, m.StagedAt.Add(MaxPendingRestoreAge)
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
	if p.Problem == "" {
		if walErr := stagedWALError(PendingRestorePath(dbPath)); walErr != nil {
			p.Problem = walErr.Error()
		}
	}
	if p.Problem == "" && !p.ExpiresAt.IsZero() && time.Now().After(p.ExpiresAt) {
		p.Problem = "staged more than " + MaxPendingRestoreAge.String() + " ago"
	}
	return p, nil
}

// CancelPendingRestore removes the staged file and its note. It reports whether
// there was one.
func CancelPendingRestore(dbPath string) (bool, error) {
	err := os.Remove(PendingRestorePath(dbPath))
	_ = os.Remove(pendingMetaPath(dbPath))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
