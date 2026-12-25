package importer

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

func TestImportUploadedEPUBIsNotHeldByPairGating(t *testing.T) {
	f := newRoutingFixture(t, models.MediaTypeBoth, map[string]string{
		"import.mode":             "external",
		"import.drop_folder":      "$DROP",
		"import.drop_pair_gating": "true",
	})
	dl := newPairDownload(t, f.downloads, f.book, models.MediaTypeEbook, f.ctx)
	src := filepath.Join(writeEbookDownload(t), "book.epub")

	if !f.s.ImportUploadedEPUB(f.ctx, dl, src) {
		t.Fatal("EPUB upload was not accepted")
	}
	assertStatus(t, f.downloads, f.ctx, dl.GUID, models.StateImportExternal)
	assertHasFileNamed(t, f.dropDir, "Title T - Author A.epub", "external drop folder")
}

func TestImportUploadedEPUBDropsACopyEvenInHardlinkMode(t *testing.T) {
	f := newRoutingFixture(t, models.MediaTypeEbook, map[string]string{
		"import.mode":           "external",
		"import.drop_folder":    "$DROP",
		"import.drop_link_mode": "hardlink",
	})
	dl := newPairDownload(t, f.downloads, f.book, models.MediaTypeEbook, f.ctx)
	src := filepath.Join(writeEbookDownload(t), "book.epub")
	if err := os.Chmod(src, 0o600); err != nil {
		t.Fatal(err)
	}

	if !f.s.ImportUploadedEPUB(f.ctx, dl, src) {
		t.Fatal("EPUB upload was not accepted")
	}
	dropped := filepath.Join(f.dropDir, "Title T - Author A.epub")
	info, err := os.Stat(dropped)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o044 == 0 {
		t.Fatalf("dropped file mode = %v, an ingesting tool running as another user cannot read it", info.Mode().Perm())
	}
	srcInfo, _ := os.Stat(src)
	if os.SameFile(info, srcInfo) {
		t.Fatal("the drop folder holds a hardlink to the private staged file")
	}
}

func TestImportUploadedEPUBHandOffRetiresOnceTheFileArrives(t *testing.T) {
	for _, stamped := range []bool{true, false} {
		f := newRoutingFixture(t, models.MediaTypeEbook, map[string]string{
			"import.mode":        "external",
			"import.drop_folder": "$DROP",
		})
		dl := &models.Download{GUID: "guid-upload-retire", Title: f.book.Title, BookID: &f.book.ID, Status: models.StateCompleted, NZBURL: "fake://url"}
		if stamped {
			dl.MediaType = models.MediaTypeEbook
		}
		if err := f.downloads.Create(f.ctx, dl); err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(writeEbookDownload(t), "book.epub")
		if !f.s.ImportUploadedEPUB(f.ctx, dl, src) {
			t.Fatal("EPUB upload was not accepted")
		}
		time.Sleep(1100 * time.Millisecond)
		arrived := filepath.Join(f.libraryDir, "Author A", "Title T.epub")
		if err := os.MkdirAll(filepath.Dir(arrived), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(arrived, bookSized("managed copy"), 0o644); err != nil {
			t.Fatal(err)
		}
		files := arrivedFiles{}
		files.note(f.book.ID, models.MediaTypeEbook, arrived, arrived)
		f.s.retireHandOffs(f.ctx, files)
		// An upload row is stamped ebook when it is created. One that carries
		// no format gets the one the drop handed off (#4649), so it retires too.
		assertStatus(t, f.downloads, f.ctx, dl.GUID, models.StateImported)
		got, err := f.downloads.GetByGUID(f.ctx, dl.GUID)
		if err != nil || got == nil {
			t.Fatalf("get download: %v", err)
		}
		if got.MediaType != models.MediaTypeEbook {
			t.Errorf("stamped=%v: media type = %q, want ebook", stamped, got.MediaType)
		}
	}
}

func TestImportUploadedEPUBReleasesAHeldAudiobookSibling(t *testing.T) {
	f := newRoutingFixture(t, models.MediaTypeBoth, map[string]string{
		"import.mode":             "external",
		"import.drop_folder":      "$DROP",
		"import.drop_pair_gating": "true",
	})
	abDL, _ := f.importFormat(t, models.MediaTypeAudiobook)
	assertStatus(t, f.downloads, f.ctx, abDL.GUID, models.StateImportHeld)

	ebookDL := newPairDownload(t, f.downloads, f.book, models.MediaTypeEbook, f.ctx)
	src := filepath.Join(writeEbookDownload(t), "book.epub")
	if !f.s.ImportUploadedEPUB(f.ctx, ebookDL, src) {
		t.Fatal("EPUB upload was not accepted")
	}

	assertStatus(t, f.downloads, f.ctx, ebookDL.GUID, models.StateImportExternal)
	assertStatus(t, f.downloads, f.ctx, abDL.GUID, models.StateImportExternal)
	assertHasFileNamed(t, f.dropDir, "Title T - Author A.epub", "ebook in the drop folder")
	assertHasFileNamed(t, f.dropDir, "audiobook.m4b", "released audiobook in the drop folder")
}
