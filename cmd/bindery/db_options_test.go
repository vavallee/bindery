package main

import (
	"testing"

	"github.com/vavallee/bindery/internal/config"
)

func TestDBOpenOptions_PreMigrationBackupSwitch(t *testing.T) {
	cfg := &config.Config{DBPath: "/c/b.db", DataDir: "/c", PreMigrationBackup: true}
	on := len(dbOpenOptions(cfg))
	cfg.PreMigrationBackup = false
	if off := len(dbOpenOptions(cfg)); off != on {
		t.Fatalf("off swaps the hook for the off marker: on=%d off=%d", on, off)
	}
}
