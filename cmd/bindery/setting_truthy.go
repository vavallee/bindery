package main

import (
	"context"
	"strings"

	"github.com/vavallee/bindery/internal/db"
)

// settingTruthy reads a setting key and returns true when the stored value
// represents "on" ("true" / "1" / "yes"). Missing keys and errors return
// false; the gatherer treats both as "not enabled."
func settingTruthy(ctx context.Context, settings *db.SettingsRepo, key string) bool {
	v, err := settings.Get(ctx, key)
	if err != nil || v == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(v.Value)) {
	case "true", "1", "yes", "on":
		return true
	}
	return false
}
