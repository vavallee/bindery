package db

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"time"
)

// This file holds the apply loop and what it tells the operator. After an
// automatic container update the log is often all there is to say what happened
// to the database, so a start with migrations to apply describes each step, and
// a start with none adds nothing beyond the schema version.

// Option adjusts Open.
type Option func(*migrationReport)

// WithBackupDir names the directory Bindery keeps its backups in, so that the
// migration messages can point at it. It changes nothing but the log.
func WithBackupDir(dir string) Option {
	return func(r *migrationReport) { r.backupDir = dir }
}

// PreMigrationBackup writes a backup of database, which is at schema version
// from and about to have pending migrations applied. An error stops the start
// before any migration runs. It lives in the caller because the backup package
// imports this one.
type PreMigrationBackup func(ctx context.Context, database *sql.DB, from, to, pending int) error

// WithoutPreMigrationBackup records that the operator switched the backup off,
// so the log can say so. Without it and without a hook the log only says that no
// backup is taken, which is all that is true of a caller that never had one.
func WithoutPreMigrationBackup() Option {
	return func(r *migrationReport) { r.backupOff = true }
}

// WithPreMigrationBackup runs fn before the first migration is applied to an
// existing database. It is not called for a new database or when nothing is
// pending.
func WithPreMigrationBackup(fn PreMigrationBackup) Option {
	return func(r *migrationReport) { r.preBackup = fn }
}

// migrationReport is what one run of the migrations found and did. dbPath and
// backupDir are for messages only and are empty for in-memory databases.
type migrationReport struct {
	dbPath    string
	backupDir string
	preBackup PreMigrationBackup
	backupOff bool

	fresh    bool // the database was created by this run
	from, to int  // schema version before and after
}

func newMigrationReport(dbPath string, opts []Option) *migrationReport {
	r := &migrationReport{dbPath: dbPath}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// migrate brings database up to the schema this build knows.
func migrate(database *sql.DB) error {
	return migrateReporting(database, &migrationReport{})
}

// logReady is the one line every successful start writes about the database.
func (r *migrationReport) logReady() {
	attrs := []any{"path", r.dbPath, "schema_version", r.to}
	switch {
	case r.fresh:
		attrs = append(attrs, "new_database", true)
	case r.from != r.to:
		attrs = append(attrs, "previous_schema_version", r.from)
	}
	slog.Info("database ready", attrs...)
}

type pendingMigration struct {
	version int
	name    string
}

// applyPending applies, in filename order, every migration schema_migrations
// does not record yet.
func applyPending(database *sql.DB, entries []os.DirEntry, report *migrationReport) error {
	recorded, err := readRecordedVersions(database)
	if err != nil {
		return err
	}
	applied := make(map[int]bool, len(recorded))
	for _, v := range recorded {
		applied[v] = true
		report.from = max(report.from, v)
	}
	report.fresh = len(recorded) == 0
	report.to = report.from

	var pending []pendingMigration
	target := report.from
	for _, entry := range entries {
		v, err := migrationVersion(entry.Name())
		if err != nil {
			return err
		}
		if !applied[v] {
			pending = append(pending, pendingMigration{version: v, name: entry.Name()})
			target = max(target, v)
		}
	}
	if len(pending) == 0 {
		return nil
	}

	if report.fresh {
		slog.Info("new database, creating the schema", "path", report.dbPath, "migrations", len(pending), "to_version", target)
	} else {
		slog.Info("database migrations pending", "path", report.dbPath, "migrations", len(pending),
			"from_version", report.from, "to_version", target)
		if report.preBackup != nil {
			if err := report.preBackup(context.Background(), database, report.from, target, len(pending)); err != nil {
				slog.Error("database migrations not applied: the backup before them failed, the schema version is unchanged", "from_version", report.from,
					"migrations", len(pending), "error", err)
				return fmt.Errorf("back up before migrating: %w", err)
			}
		} else {
			msg := "no backup is taken automatically before migrating, and an older Bindery will not start " +
				"on the upgraded database. Manual and scheduled backups are in backup_dir"
			if report.backupOff {
				msg += ". The backup before migrating is switched off (BINDERY_PRE_MIGRATION_BACKUP=off)"
			}
			slog.Warn(msg, "backup_dir", report.backupDir)
		}
	}

	start := time.Now()
	for done, m := range pending {
		content, err := migrationsFS.ReadFile("migrations/" + m.name)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", m.name, err)
		}
		stepStart := time.Now()
		if err := applyMigration(database, m.version, m.name, string(content)); err != nil {
			report.logFailure(m, done, stepStart, err)
			return err
		}
		report.to = max(report.to, m.version)
		slog.Info("applied migration", "version", m.version, "file", m.name,
			"duration_ms", time.Since(stepStart).Milliseconds())
	}
	slog.Info("database migrations finished", "migrations", len(pending), "from_version", report.from,
		"to_version", report.to, "duration_ms", time.Since(start).Milliseconds())
	return nil
}

// logFailure says which migration failed and what the operator can do. done is
// how many migrations this run had already applied and started when the failed
// one began.
func (r *migrationReport) logFailure(m pendingMigration, done int, started time.Time, err error) {
	var todo string
	switch {
	case r.fresh:
		todo = "Fix the cause in the error and start again. If it repeats, report this line"
	case done == 0:
		todo = "This migration was rolled back and no other was applied, so the version you ran before " +
			"still starts on this database. Fix the cause in the error, or go back and report this line"
	default:
		todo = "This migration was rolled back but the earlier ones stay applied, so the version you ran " +
			"before will not start. Fix the cause in the error and start again, or restore a backup taken " +
			"before the upgrade from backup_dir (docs/DEPLOYMENT.md, Upgrading)"
	}
	slog.Error("database migration failed", "version", m.version, "file", m.name,
		"applied_before_failure", done, "duration_ms", time.Since(started).Milliseconds(),
		"backup_dir", r.backupDir, "what_to_do", todo, "error", err)
}

// explainRefusal rewords the version reconciliation error for the case an
// operator actually meets: a database that a newer Bindery has migrated. Any
// other failure is returned unchanged.
func (r *migrationReport) explainRefusal(database *sql.DB, entries []os.DirEntry, cause error) error {
	recorded, err := readRecordedVersions(database)
	if err != nil || len(recorded) == 0 {
		return cause
	}
	known := 0
	for _, entry := range entries {
		if v, err := migrationVersion(entry.Name()); err == nil {
			known = max(known, v)
		}
	}
	newest := recorded[len(recorded)-1]
	if newest <= known {
		return cause
	}
	backups := "your backups"
	if r.backupDir != "" {
		backups = r.backupDir
	}
	// The reconciliation error names the first version past the migration count,
	// which is not the newest and calls the table corrupt, so it is replaced. The
	// opening words stay, because they are what people search for.
	return fmt.Errorf("schema_migrations contains version %d, but this Bindery only knows up to %d: "+
		"the database was written by a newer Bindery. Start the newer version again. To stay on this version, "+
		"stop Bindery, copy a backup taken before the upgrade (see %s) to %s and start again; "+
		"changes made since that backup are lost", newest, known, backups, PendingRestorePath(r.dbPath))
}
