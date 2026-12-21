package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// rawDry runs a dry run and returns the response as plain JSON, so the field
// names below are the ones the web client reads (web/src/api/system.ts,
// ForgetMissingResult), not the Go struct's.
func (f *forgetFixture) rawDry(format string) map[string]any {
	f.t.Helper()
	rec := f.call(`{"format":"` + format + `","dryRun":true}`)
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		f.t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return m
}

// The body the Settings page sends (ForgetMissingSection.tsx: format, dryRun,
// expectedFiles, expectedHash, confirmToken, confirmCount, each copied from the
// dry run's files, setHash, pendingToken, pendingCount) must be accepted by
// the handler, with and without pending folders.
func TestForgetMissingAcceptsExactlyWhatTheWebClientSends(t *testing.T) {
	for _, withPending := range []bool{false, true} {
		name := "no pending folders"
		if withPending {
			name = "pending folder"
		}
		t.Run(name, func(t *testing.T) {
			f := newForgetFixture(t)
			var b *models.Book
			if withPending {
				b, _ = f.audioBook("fm-contract")
			} else {
				b = f.book("fm-contract", models.MediaTypeEbook, 0, map[string]string{"ebook": filepath.Join(f.root, "gone.epub")})
			}
			format := "ebook"
			if withPending {
				format = "audiobook"
			}
			dry := f.rawDry(format)
			if (dry["pendingCount"].(float64) > 0) != withPending {
				t.Fatalf("pendingCount = %v", dry["pendingCount"])
			}
			if tok, _ := dry["pendingToken"].(string); tok == "" {
				t.Fatal("pendingToken must be non empty even with no pending folders; the client sends it back as is")
			}
			body, err := json.Marshal(map[string]any{
				"format":        format,
				"dryRun":        false,
				"expectedFiles": dry["files"],
				"expectedHash":  dry["setHash"],
				"confirmToken":  dry["pendingToken"],
				"confirmCount":  dry["pendingCount"],
			})
			if err != nil {
				t.Fatal(err)
			}
			if rec := f.call(string(body)); rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			if f.fileCount(b.ID) != 0 {
				t.Fatal("the web client's body did not forget the row")
			}
		})
	}
}

// T3: a live tracked file of any format proves the first level folder is
// mounted, so a dead ebook row beside a live audiobook is forgotten without
// confirmation. A second level mount such as Author/ebooks is not detected.
func TestForgetMissingLiveFileOfAnotherFormatVouchesForTheFolder(t *testing.T) {
	f := newForgetFixture(t)
	f.liveInAudio("alive-audio")
	dead := filepath.Join(f.root, "audio", "A", "dead.epub")
	b := f.book("fm-other-format", models.MediaTypeEbook, 0, map[string]string{"ebook": dead})
	dry := decodeForget(t, f.call(`{"format":"ebook"}`))
	if dry.Files != 1 || dry.PendingCount != 0 || len(dry.BlockedRoots) != 0 {
		t.Fatalf("dry run = %+v, want 1 file and nothing to confirm", dry)
	}
	if rec := f.apply("ebook", 0); rec.Code != http.StatusOK || f.fileCount(b.ID) != 0 {
		t.Fatalf("status %d files %d", rec.Code, f.fileCount(b.ID))
	}
}

// T10: a parent folder that cannot be listed is not proof the file is gone.
// The row is kept and nothing is reported as blocked.
func TestForgetMissingKeepsRowWhenTheParentFolderCannotBeListed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can list any directory")
	}
	f := newForgetFixture(t)
	f.liveInAudio("alive")
	b, _ := f.audioBook("fm-unlistable")
	dir := filepath.Join(f.root, "audio", "A")
	if err := os.Chmod(dir, 0o111); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	dry := decodeForget(t, f.call(`{"format":"audiobook"}`))
	if dry.Files != 0 || len(dry.BlockedRoots) != 0 {
		t.Fatalf("dry run = %+v, want the row quietly kept", dry)
	}
	if b == nil || f.fileCount(b.ID) != 1 {
		t.Fatal("row removed")
	}
}
