package main

import (
	"testing"

	"github.com/vavallee/bindery/internal/config"
)

func TestDBOpenOptions_PreMigrationBackupSwitch(t *testing.T) {
	cfg := &config.Config{DBPath: "/c/b.db", DataDir: "/c", PreMigrationBackup: true}
	on := len(dbOpenOptions(cfg))
	cfg.PreMigrationBackup = false
	if off := len(dbOpenOptions(cfg)); off != on-1 {
		t.Fatalf("off should drop exactly the backup option: on=%d off=%d", on, off)
	}
}
