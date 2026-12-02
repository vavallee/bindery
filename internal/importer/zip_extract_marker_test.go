package importer

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An entry named like the marker, in any case, file or folder, at any depth,
// is skipped: a folder of that name would stop the real marker being written,
// make a retry believe the folder was done, and keep the move mode sweep away.
func TestZipExtraction_MarkerNamedEntriesAreSkipped(t *testing.T) {
	for _, name := range []string{
		".bindery-extracted-zip/", "sub/.bindery-extracted-zip", ".BINDERY-EXTRACTED-ZIP",
		".Bindery-Extracted-Zip/x.txt", "sub/.BINDERY-EXTRACTED-ZIP/",
	} {
		t.Run(name, func(t *testing.T) {
			folder, roots := newJobFolder(t)
			writeZipFile(t, folder, "a.zip", buildZip(t, zipEnt{name: "ok.txt", body: []byte("ok")}, zipEnt{name: name, body: bodyOf(name)}))
			out, err := extractZipsInFolder(context.Background(), folder, roots)
			if err != nil {
				t.Fatal(err)
			}
			if out.marker != 1 || out.files != 1 {
				t.Errorf("skipped marker entries %d, files %d, want 1 and 1", out.marker, out.files)
			}
			if !strings.Contains(out.note(), "named like Bindery's own marker") {
				t.Errorf("note %q does not say why", out.note())
			}
			fi, err := os.Lstat(filepath.Join(folder, zipExtractedMarker))
			if err != nil || !fi.Mode().IsRegular() {
				t.Fatalf("the marker is not a regular file: %v %v", fi, err)
			}
			entries, _ := os.ReadDir(folder)
			for _, e := range entries {
				if e.Name() != zipExtractedMarker && strings.EqualFold(e.Name(), ".bindery-extracted-zip") {
					t.Errorf("a marker named entry was written: %s", e.Name())
				}
			}
			if sub, err := os.ReadDir(filepath.Join(folder, "sub")); err == nil && len(sub) != 0 {
				t.Errorf("a nested marker named entry was written: %v", sub)
			}
		})
	}
}

func bodyOf(name string) []byte {
	if name[len(name)-1] == '/' {
		return nil
	}
	return []byte("x")
}

func TestZipExtraction_MoveModeSweepsAfterMarkerFolderAttempt(t *testing.T) {
	s, dl, ctx, jobDir := moveModeJob(t, map[string][]byte{
		"a.zip": buildZip(t, zipEnt{name: "Author - Title.epub", body: testEpubBytes(t)}, zipEnt{name: ".bindery-extracted-zip/", mode: fs.ModeDir | 0o755}),
	})
	s.tryImportInternal(ctx, dl, jobDir, "sabnzbd", "nzo-1", "", nil, nil)
	assertImported(t, ctx, s, dl)
	assertGone(t, jobDir, "the job folder with its zip and marker")
}

func TestSweepRecognisesTheMarkerInAnyCase(t *testing.T) {
	s, dl, ctx, jobDir := moveModeJob(t, map[string][]byte{
		"a.zip":                  buildZip(t, zipEnt{name: "Author - Title.epub", body: testEpubBytes(t)}),
		"Author - Title.epub":    testEpubBytes(t),
		".BINDERY-EXTRACTED-ZIP": []byte("marker"),
	})
	s.tryImportInternal(ctx, dl, jobDir, "sabnzbd", "nzo-1", "", nil, nil)
	assertImported(t, ctx, s, dl)
	assertGone(t, jobDir, "the job folder swept with an upper case marker")
}

func TestZipExtraction_EmptyArchiveIsNotRefusedForLackOfSpace(t *testing.T) {
	old := zipFreeSpaceFn
	zipFreeSpaceFn = func(string) (int64, bool) { return 1 << 20, true } // under the margin
	t.Cleanup(func() { zipFreeSpaceFn = old })
	folder, roots := newJobFolder(t)
	writeZipFile(t, folder, "a.zip", buildZip(t, zipEnt{name: "d/", mode: fs.ModeDir | 0o755}, zipEnt{name: "empty.txt"}))
	if _, err := extractZipsInFolder(context.Background(), folder, roots); err != nil {
		t.Fatalf("an archive that unpacks to nothing was refused: %v", err)
	}
}

func TestSkipZipEntryName(t *testing.T) {
	for _, c := range []struct {
		name    string
		windows bool
		skip    bool
	}{
		{"CON", true, true}, {"nul.txt", true, true}, {"dir/Aux.epub", true, true}, {"com1", true, true},
		{"LPT9.x", true, true}, {"Aux.Armes.Citoyens.epub", true, true},
		{"trailing.", true, true}, {"dir/space ", true, true}, {"a/b./c", true, true}, {"Mr./a.epub", true, true},
		{"console.epub", true, false}, {"Book. Title.epub", true, false}, {"dir/.hidden", true, false},
		// Linux and macOS: ordinary book names are kept.
		{"CON", false, false}, {"Con.epub", false, false}, {"x/nul.epub", false, false}, {"CON.tar.gz", false, false},
		{"Mr./a.epub", false, false}, {"Vol. 1./a", false, false}, {"A.B.", false, false},
		{"Tolkien, J.R.R./Hobbit.epub", false, false}, {"Aux.Armes.Citoyens.epub", false, false},
		// A colon is skipped everywhere.
		{"file:stream", false, true}, {"dir/a:b.epub", false, true}, {"file:stream", true, true},
	} {
		if got := skipZipEntryName(c.name, c.windows); got != c.skip {
			t.Errorf("skipZipEntryName(%q, windows=%v) = %v, want %v", c.name, c.windows, got, c.skip)
		}
	}
}

// An ordinary name with a trailing dot does not refuse the whole archive on
// this host, and a colon entry is skipped while the book next to it extracts.
func TestZipExtraction_OrdinaryNamesDoNotRefuseTheArchive(t *testing.T) {
	folder, roots := newJobFolder(t)
	writeZipFile(t, folder, "a.zip", buildZip(t,
		zipEnt{name: "Tolkien, J.R.R./Hobbit.epub", body: []byte("book")},
		zipEnt{name: "Con.epub", body: []byte("book")},
		zipEnt{name: "file:stream", body: []byte("x")}))
	out, err := extractZipsInFolder(context.Background(), folder, roots)
	if err != nil {
		t.Fatalf("an ordinary archive was refused: %v", err)
	}
	if out.unsafeNames != 1 {
		t.Errorf("skipped names %d, want 1 (the colon)", out.unsafeNames)
	}
	if _, err := os.Stat(filepath.Join(folder, "Tolkien, J.R.R.", "Hobbit.epub")); err != nil {
		t.Errorf("a book in a folder with dots was not extracted: %v", err)
	}
	if !strings.Contains(out.note(), "colon") {
		t.Errorf("note %q does not say why", out.note())
	}
}

func TestZipExtraction_MarkerInAnyCaseStopsAnotherExtraction(t *testing.T) {
	folder, roots := newJobFolder(t)
	writeZipFile(t, folder, ".BINDERY-EXTRACTED-ZIP", []byte("m"))
	writeZipFile(t, folder, "a.zip", buildZip(t, zipEnt{name: "b.txt", body: []byte("b")}))
	out, err := extractZipsInFolder(context.Background(), folder, roots)
	if err != nil || !out.done {
		t.Fatalf("done %v err %v, want done", out.done, err)
	}
	if _, err := os.Stat(filepath.Join(folder, "b.txt")); err == nil {
		t.Error("a folder with an upper case marker was extracted again")
	}
}
