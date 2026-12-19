package api

import (
	"context"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/soulseek"
)

// #4519: the wait for slskd is a registered setting with a range, and a stored
// value outside it falls back to the default instead of reaching the search.
func TestSlskdSearchWaitSetting(t *testing.T) {
	d, ok := LookupSettingDescriptor(SettingSlskdSearchWaitSeconds)
	if !ok || d.Default != "45" || d.Min != "5" || d.Max != "100" || d.Description == "" {
		t.Fatalf("descriptor = %+v, %v", d, ok)
	}
	for v, wantErr := range map[string]bool{"5": false, "45": false, "100": false, "4": true, "101": true, "abc": true, "": false} {
		if err := validateSettingValue(SettingSlskdSearchWaitSeconds, v); (err != nil) != wantErr {
			t.Errorf("validate %q: err=%v, wantErr=%v", v, err, wantErr)
		}
	}

	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	settings := db.NewSettingsRepo(database)
	h := &IndexerHandler{settings: settings}
	ctx := context.Background()

	if got := h.slskdSearchWait(ctx); got != 45*time.Second {
		t.Errorf("no setting: %s, want the 45s default", got)
	}
	for v, want := range map[string]time.Duration{"90": 90 * time.Second, "5": 5 * time.Second, "3": soulseek.DefaultWait, "500": soulseek.DefaultWait, "x": soulseek.DefaultWait} {
		if err := settings.Set(ctx, SettingSlskdSearchWaitSeconds, v); err != nil {
			t.Fatal(err)
		}
		if got := h.slskdSearchWait(ctx); got != want {
			t.Errorf("setting %q: %s, want %s", v, got, want)
		}
	}
}
