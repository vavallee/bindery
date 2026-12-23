package db

import (
	"context"

	"github.com/vavallee/bindery/internal/models"
)

// SettingAuthorMonitorOnBookAdd is the install wide choice for whether an
// author Bindery creates because a person added one of their books comes in
// monitored (#4440). Only the literal "true" turns it on.
const SettingAuthorMonitorOnBookAdd = "author.monitor_on_book_add"

// ApplyBookAddAuthorDefaults marks an author monitored when
// SettingAuthorMonitorOnBookAdd is on, so the scheduled searches cover the
// book that brought the author in. Call it before ApplyAuthorCreateDefaults,
// and only on the book add paths a person drives (Add Book, Add by hand,
// request approval). Imports and the Add Author dialog never call it.
//
// It also pins the author's monitor new items policy to "none", whatever the
// install default says. A monitored author whose policy is "all" gets the whole
// bibliography added, and monitored per the monitor mode, by the next refresh,
// which with the default mode "all" would grab a catalogue the person never
// asked for when they added one book.
func ApplyBookAddAuthorDefaults(ctx context.Context, settings *SettingsRepo, a *models.Author) {
	if settings == nil || a == nil {
		return
	}
	s, err := settings.Get(ctx, SettingAuthorMonitorOnBookAdd)
	if err != nil || s == nil || s.Value != "true" {
		return
	}
	a.Monitored = true
	a.MonitorNewItems = models.AuthorMonitorNewItemsNone
}
