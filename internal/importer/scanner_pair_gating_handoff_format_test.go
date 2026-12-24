package importer

import (
	"context"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// assertMediaType checks the format stamped on the stored download row.
func assertMediaType(t *testing.T, downloads *db.DownloadRepo, ctx context.Context, guid, want string) {
	t.Helper()
	got, err := downloads.GetByGUID(ctx, guid)
	if err != nil || got == nil {
		t.Fatalf("get download %s: %v", guid, err)
	}
	if got.MediaType != want {
		t.Errorf("download %s media type = %q, want %q", guid, got.MediaType, want)
	}
}

// A manual import's row carries no format. When pair gating holds one and the
// other format later releases it, each row is stamped with the format it
// dropped itself, not the format of the download that released it (#4649), so
// a library scan can retire both.
func TestPairGating_ReleasedManualRowKeepsItsOwnFormat(t *testing.T) {
	s, settings, downloads, _, _, dropDir, book, ctx := pairFixture(t, models.MediaTypeBoth)
	setPairSettings(t, settings, ctx, map[string]string{
		"import.drop_folder":      dropDir,
		"import.drop_pair_gating": "true",
	})
	manual := withManualFlag(ctx, true)

	audioDL := newPairDownload(t, downloads, book, "audiobook", ctx)
	s.tryImportInternal(manual, audioDL, writeAudiobookDownload(t), "", "", "", nil, nil)
	assertStatus(t, downloads, ctx, audioDL.GUID, models.StateImportHeld)
	assertMediaType(t, downloads, ctx, audioDL.GUID, "")

	ebookDL := newPairDownload(t, downloads, book, "ebook", ctx)
	s.tryImportInternal(manual, ebookDL, writeEbookDownload(t), "", "", "", nil, nil)

	assertStatus(t, downloads, ctx, audioDL.GUID, models.StateImportExternal)
	assertStatus(t, downloads, ctx, ebookDL.GUID, models.StateImportExternal)
	assertMediaType(t, downloads, ctx, audioDL.GUID, models.MediaTypeAudiobook)
	assertMediaType(t, downloads, ctx, ebookDL.GUID, models.MediaTypeEbook)
}

// The timeout sweep releases a held manual row alone and stamps it with the
// format of its own files.
func TestPairGating_TimeoutReleaseStampsTheHeldFormat(t *testing.T) {
	s, settings, downloads, _, database, dropDir, book, ctx := pairFixture(t, models.MediaTypeBoth)
	setPairSettings(t, settings, ctx, map[string]string{
		"import.drop_folder":      dropDir,
		"import.drop_pair_gating": "true",
	})

	dl := newPairDownload(t, downloads, book, "audiobook", ctx)
	s.tryImportInternal(withManualFlag(ctx, true), dl, writeAudiobookDownload(t), "", "", "", nil, nil)
	assertStatus(t, downloads, ctx, dl.GUID, models.StateImportHeld)

	old := time.Now().Add(-100 * time.Hour).UTC()
	if _, err := database.ExecContext(ctx, "UPDATE downloads SET completed_at=? WHERE id=?", old, dl.ID); err != nil {
		t.Fatalf("backdate completed_at: %v", err)
	}
	s.sweepHeldPairGating(context.Background())

	assertStatus(t, downloads, ctx, dl.GUID, models.StateImportExternal)
	assertMediaType(t, downloads, ctx, dl.GUID, models.MediaTypeAudiobook)
}
