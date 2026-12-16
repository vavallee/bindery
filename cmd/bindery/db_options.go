package main

import (
	"github.com/vavallee/bindery/internal/backup"
	"github.com/vavallee/bindery/internal/config"
	"github.com/vavallee/bindery/internal/db"
)

// dbOpenOptions says where backups live and, unless BINDERY_PRE_MIGRATION_BACKUP
// is off, has Open write one before it applies migrations to an existing
// database (#4489).
func dbOpenOptions(cfg *config.Config) []db.Option {
	opts := []db.Option{db.WithBackupDir(backup.NewStore(nil, cfg.DBPath, cfg.DataDir).Dir())}
	if cfg.PreMigrationBackup {
		return append(opts, db.WithPreMigrationBackup(backup.PreMigrationHook(cfg.DBPath, cfg.DataDir)))
	}
	return append(opts, db.WithoutPreMigrationBackup())
}
