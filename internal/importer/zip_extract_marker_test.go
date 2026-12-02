package importer

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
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
			if _, err := extractZipsInFolder(context.Background(), folder, roots); err != nil {
				t.Fatal(err)
			}
			fi, err := os.Lstat(filepath.Join(folder, zipExtractedMarker))
			if err != nil || !fi.Mode().IsRegular() {
				t.Fatalf("the marker is not a regular file: %v %v", fi, err)
			}
			entries, _ := os.ReadDir(folder)
			for _, e := range entries {
				if e.Name() != zipExtractedMarker && namesZipMarker(e.Name()) {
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

func TestCleanZipEntryName_WindowsNames(t *testing.T) {
	for name, ok := range map[string]bool{
		"CON": false, "nul.txt": false, "dir/Aux.epub": false, "com1": false, "LPT9.x": false,
		"trailing.": false, "dir/space ": false, "a/b./c": false,
		"console.epub": true, "Book. Title.epub": true, "dir/.hidden": true, "comma.txt": true,
	} {
		if _, err := cleanZipEntryName(name); (err == nil) != ok {
			t.Errorf("cleanZipEntryName(%q) err = %v, want ok = %v", name, err, ok)
		}
	}
}
