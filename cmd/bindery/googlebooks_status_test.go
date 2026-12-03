package main

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/api"
	"github.com/vavallee/bindery/internal/db"
)

func TestGoogleBooksKeyConfigured(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	settings := db.NewSettingsRepo(database)
	ctx := context.Background()
	check := func(step string, want bool) {
		t.Helper()
		if got := googleBooksKeyConfigured(ctx, settings); got != want {
			t.Errorf("%s: configured = %v, want %v", step, got, want)
		}
	}
	set := func(key, value string) {
		t.Helper()
		if err := settings.Set(ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}

	check("nothing stored", false)
	set(legacySettingGoogleBooksAPIKey, "AIza-old")
	check("legacy spelling only", true)
	set(settingGoogleBooksAPIKey, "")
	check("cleared key shadows the legacy one", false)
	set(settingGoogleBooksAPIKey, "AIza-new")
	check("current spelling", true)
}

func TestCalibrePluginKeyConfigured(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	settings := db.NewSettingsRepo(database)
	ctx := context.Background()
	for _, step := range []struct {
		value string
		want  bool
	}{{"", false}, {"  ", false}, {"k3y", true}} {
		if err := settings.Set(ctx, api.SettingCalibrePluginAPIKey, step.value); err != nil {
			t.Fatal(err)
		}
		if got := calibrePluginKeyConfigured(ctx, settings); got != step.want {
			t.Errorf("stored %q: configured = %v, want %v", step.value, got, step.want)
		}
	}
}
