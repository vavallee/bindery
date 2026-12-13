package db

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// #4440: only the literal "true" monitors an author added with a book, and it
// always comes with monitor new items "none".
func TestApplyBookAddAuthorDefaults(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	settings := NewSettingsRepo(database)
	ctx := context.Background()

	for _, tc := range []struct {
		value string // "" leaves the setting unset
		want  bool
	}{{"", false}, {"false", false}, {"TRUE", false}, {"true", true}} {
		if tc.value != "" {
			if err := settings.Set(ctx, SettingAuthorMonitorOnBookAdd, tc.value); err != nil {
				t.Fatal(err)
			}
		}
		a := &models.Author{MonitorNewItems: models.AuthorMonitorNewItemsAll}
		ApplyBookAddAuthorDefaults(ctx, settings, a)
		wantItems := models.AuthorMonitorNewItemsAll
		if tc.want {
			wantItems = models.AuthorMonitorNewItemsNone
		}
		if a.Monitored != tc.want || a.MonitorNewItems != wantItems {
			t.Errorf("%q: monitored=%v newItems=%q, want %v %q", tc.value, a.Monitored, a.MonitorNewItems, tc.want, wantItems)
		}
	}

	// Nothing to read, or nothing to write to, changes nothing.
	a := &models.Author{}
	ApplyBookAddAuthorDefaults(ctx, nil, a)
	ApplyBookAddAuthorDefaults(ctx, settings, nil)
	if a.Monitored {
		t.Error("nil settings monitored the author")
	}
}
