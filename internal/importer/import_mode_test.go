package importer

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

func TestImportUploadedEPUBCopiesIntoLibraryAndRejectsDuplicate(t *testing.T) {
	f := newRoutingFixture(t, models.MediaTypeEbook, map[string]string{
		"import.mode": "external",
	})
	dl := newPairDownload(t, f.downloads, f.book, models.MediaTypeEbook, f.ctx)
	src := filepath.Join(writeEbookDownload(t), "book.epub")

	if !f.s.ImportUploadedEPUB(f.ctx, dl, src) {
		t.Fatal("first EPUB upload was not accepted")
	}
	assertStatus(t, f.downloads, f.ctx, dl.GUID, models.StateImported)
	assertHasFileNamed(t, f.libraryDir, "Title T - Author A.epub", "ebook library")
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("copy must leave the staged source available for cleanup: %v", err)
	}
	if f.s.ImportUploadedEPUB(f.ctx, dl, src) {
		t.Fatal("second EPUB upload should be rejected")
	}
}

func TestImportUploadedEPUBHandsOffToTheDropFolderInExternalMode(t *testing.T) {
	f := newRoutingFixture(t, models.MediaTypeEbook, map[string]string{
		"import.mode":        "external",
		"import.drop_folder": "$DROP",
	})
	dl := newPairDownload(t, f.downloads, f.book, models.MediaTypeEbook, f.ctx)
	src := filepath.Join(writeEbookDownload(t), "book.epub")

	if !f.s.ImportUploadedEPUB(f.ctx, dl, src) {
		t.Fatal("EPUB upload was not accepted")
	}
	assertStatus(t, f.downloads, f.ctx, dl.GUID, models.StateImportExternal)
	assertHasFileNamed(t, f.dropDir, "Title T - Author A.epub", "external drop folder")
	assertNoFiles(t, f.libraryDir, "ebook library")
}

// TestHardlinkFile verifies that HardlinkFile creates a hard link so both
// paths refer to the same inode, and that the source is not removed.
func TestHardlinkFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.epub")
	dst := filepath.Join(dir, "subdir", "dst.epub")

	if err := os.WriteFile(src, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := HardlinkFile(src, dst); err != nil {
		t.Fatalf("HardlinkFile: %v", err)
	}

	// Both files must exist.
	if _, err := os.Stat(src); err != nil {
		t.Error("source was removed after hardlink — source must survive")
	}
	if _, err := os.Stat(dst); err != nil {
		t.Errorf("destination not found: %v", err)
	}

	// Same inode = true hardlink.
	srcInfo, _ := os.Stat(src)
	dstInfo, _ := os.Stat(dst)
	if !os.SameFile(srcInfo, dstInfo) {
		t.Error("src and dst are not the same inode — hardlink not created")
	}
}

// TestCopyFileMode verifies that CopyFileCtx duplicates the file and leaves the source intact.
func TestCopyFileMode(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.epub")
	dst := filepath.Join(dir, "subdir", "dst.epub")
	content := []byte("book content")

	if err := os.WriteFile(src, content, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := CopyFileCtx(t.Context(), src, dst); err != nil {
		t.Fatalf("CopyFileCtx: %v", err)
	}

	if _, err := os.Stat(src); err != nil {
		t.Error("source was removed after copy — source must survive")
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read dst: %v", err)
	}
	if string(got) != string(content) {
		t.Errorf("dst content = %q, want %q", got, content)
	}

	srcInfo, _ := os.Stat(src)
	dstInfo, _ := os.Stat(dst)
	if os.SameFile(srcInfo, dstInfo) {
		t.Error("src and dst share an inode — expected an independent copy, not a hardlink")
	}
}

// TestHardlinkDir verifies that HardlinkDir mirrors a directory tree by
// creating hard links for each file, and that the source tree is untouched.
func TestHardlinkDir(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "audiobook")
	dst := filepath.Join(dir, "library", "audiobook")

	// Build a simple tree: root file + nested file.
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o750); err != nil {
		t.Fatal(err)
	}
	files := []string{
		filepath.Join(src, "part1.mp3"),
		filepath.Join(src, "sub", "part2.mp3"),
	}
	for _, f := range files {
		if err := os.WriteFile(f, []byte(filepath.Base(f)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := HardlinkDir(src, dst); err != nil {
		t.Fatalf("HardlinkDir: %v", err)
	}

	// Source must still exist.
	for _, f := range files {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("source file removed: %s", f)
		}
	}

	// Destination files must exist and share inodes with source.
	rel := []string{"part1.mp3", filepath.Join("sub", "part2.mp3")}
	for i, r := range rel {
		dstFile := filepath.Join(dst, r)
		dstInfo, err := os.Stat(dstFile)
		if err != nil {
			t.Errorf("dst file not found: %s", dstFile)
			continue
		}
		srcInfo, _ := os.Stat(files[i])
		if !os.SameFile(srcInfo, dstInfo) {
			t.Errorf("%s: not the same inode — hardlink not created", r)
		}
	}
}

// TestCopyDirMode verifies that CopyDirCtx duplicates a directory tree and leaves
// the source intact.
func TestCopyDirMode(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "audiobook")
	dst := filepath.Join(dir, "library", "audiobook")

	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o750); err != nil {
		t.Fatal(err)
	}
	srcFile := filepath.Join(src, "part1.mp3")
	if err := os.WriteFile(srcFile, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := CopyDirCtx(t.Context(), src, dst); err != nil {
		t.Fatalf("CopyDirCtx: %v", err)
	}

	if _, err := os.Stat(srcFile); err != nil {
		t.Error("source removed after CopyDirCtx — source must survive")
	}

	dstFile := filepath.Join(dst, "part1.mp3")
	got, err := os.ReadFile(dstFile)
	if err != nil {
		t.Fatalf("read dst file: %v", err)
	}
	if string(got) != "audio" {
		t.Errorf("dst content = %q, want %q", got, "audio")
	}
}

// TestImportMode_Default verifies that a Scanner with no settings and no path
// hints (empty strings) falls back to "copy" mode (safe cross-device default).
func TestImportMode_Default(t *testing.T) {
	s := &Scanner{}
	if got := s.importMode(context.TODO(), "", ""); got != "copy" {
		t.Errorf("importMode without settings = %q, want %q", got, "copy")
	}
}

// TestImportMode_DefaultHardlinkSameDevice verifies that when no import.mode
// setting is configured but src and dst are on the same filesystem, importMode
// returns "hardlink" (free disk cost, preserves seeding).
func TestImportMode_DefaultHardlinkSameDevice(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "downloads", "audiobook")
	dst := filepath.Join(dir, "library", "Author", "Book")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}

	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	sr := db.NewSettingsRepo(database)
	s := &Scanner{}
	s.WithSettings(sr)

	// No import.mode setting → must default to "hardlink" on same filesystem.
	got := s.importMode(context.Background(), src, dst)
	if got != "hardlink" {
		t.Errorf("no-setting same-device: importMode = %q, want %q", got, "hardlink")
	}
}

// TestImportMode_DefaultHardlinkSameDevice_DstNotExist is the regression test
// for the bug fixed in #705 (finding 5): importMode must choose "hardlink" when
// src and dst share a filesystem even if the destination path does not yet exist.
// Before the fix, sameDevice statted the not-yet-created dst directly, always
// got an error, and fell back to "copy" — making the hardlink path unreachable.
func TestImportMode_DefaultHardlinkSameDevice_DstNotExist(t *testing.T) {
	dir := t.TempDir()
	// src exists; dst is a deeply nested path that has never been created.
	src := filepath.Join(dir, "downloads", "audiobook")
	dst := filepath.Join(dir, "library", "Author", "Book", "audiobook")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	// Intentionally do NOT create dst or any of its parents under "library/".

	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	sr := db.NewSettingsRepo(database)
	s := &Scanner{}
	s.WithSettings(sr)

	// Both paths are under the same tempdir (same filesystem). With no
	// import.mode setting and a non-existent destination, importMode must still
	// return "hardlink" by statting dst's nearest existing ancestor.
	got := s.importMode(context.Background(), src, dst)
	if got != "hardlink" {
		t.Errorf("non-existent dst same-device: importMode = %q, want %q (hardlink path unreachable — bug #705 finding 5 regression)", got, "hardlink")
	}
}

// TestResolveImportMode covers the helper the import pipeline uses to choose a
// placement mode against the real destination root (#1254). An explicit mode is
// returned verbatim; the auto default keys hardlink-vs-copy off the destRoot
// argument it is given (which the call sites now set to the per-author /
// audiobook root rather than s.libraryDir).
func TestResolveImportMode(t *testing.T) {
	s := &Scanner{}

	// Explicit configured modes are returned as-is regardless of src/dst.
	for _, m := range []string{"move", "copy", "hardlink", "external"} {
		if got := s.resolveImportMode(m, "/any/src", "/any/dst"); got != m {
			t.Errorf("explicit configuredMode %q: got %q", m, got)
		}
	}

	// Auto (empty configuredMode), same-device src/destRoot → hardlink.
	dir := t.TempDir()
	src := filepath.Join(dir, "downloads")
	destRoot := filepath.Join(dir, "library")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(destRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := s.resolveImportMode("", src, destRoot); got != "hardlink" {
		t.Errorf("auto same-device: got %q, want hardlink", got)
	}

	// Auto with empty paths → safe cross-device default copy.
	if got := s.resolveImportMode("", "", ""); got != "copy" {
		t.Errorf("auto empty paths: got %q, want copy", got)
	}
}

// TestImportMode_Settings exercises all branches of importMode when a real
// SettingsRepo is attached: "copy", "hardlink", unknown value, and absent key.
func TestImportMode_Settings(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	sr := db.NewSettingsRepo(database)

	s := &Scanner{}
	s.WithSettings(sr)

	cases := []struct {
		setValue string // "" means don't set the key
		want     string
	}{
		{setValue: "copy", want: "copy"},
		{setValue: "hardlink", want: "hardlink"},
		{setValue: "move", want: "move"},
		{setValue: "invalid", want: "copy"}, // unknown value falls back to safe default (cross-device assumed for empty paths)
		{setValue: "", want: "copy"},        // absent key falls back to safe default (cross-device assumed for empty paths)
	}

	for _, tc := range cases {
		// Reset the setting before each case.
		_ = sr.Delete(ctx, "import.mode")
		if tc.setValue != "" {
			if err := sr.Set(ctx, "import.mode", tc.setValue); err != nil {
				t.Fatalf("Set: %v", err)
			}
		}
		// Pass empty paths so sameDevice() returns false → default is "copy".
		got := s.importMode(ctx, "", "")
		if got != tc.want {
			t.Errorf("setValue=%q: importMode = %q, want %q", tc.setValue, got, tc.want)
		}
	}
}

// TestEffectiveConfiguredMode covers the #1542 usenet remap: hardlink (and
// the auto default) exists to preserve torrent seeding, which a finished
// usenet job doesn't do, so both resolve to move for sabnzbd/nzbget
// downloads. Explicit copy/move/external are honoured, and torrent or
// client-less imports pass through untouched.
func TestEffectiveConfiguredMode(t *testing.T) {
	cases := []struct {
		mode, clientType, want string
	}{
		// Usenet clients: auto and hardlink collapse to move.
		{"", "sabnzbd", "move"},
		{"hardlink", "sabnzbd", "move"},
		{"", "nzbget", "move"},
		{"hardlink", "nzbget", "move"},
		// Usenet clients: explicit copy/move/external honoured.
		{"copy", "sabnzbd", "copy"},
		{"move", "nzbget", "move"},
		{"external", "sabnzbd", "external"},
		// Torrent clients: untouched, including auto.
		{"", "qbittorrent", ""},
		{"hardlink", "transmission", "hardlink"},
		{"copy", "deluge", "copy"},
		// Client-less imports (drop folder, ABS, manual): untouched.
		{"", "", ""},
		{"hardlink", "", "hardlink"},
	}
	for _, c := range cases {
		if got := effectiveConfiguredMode(c.mode, c.clientType); got != c.want {
			t.Errorf("effectiveConfiguredMode(%q, %q) = %q, want %q", c.mode, c.clientType, got, c.want)
		}
	}
}

// TestDirectoryPlacementSkipsDownloadArtifacts covers the #1542 receipt
// filtering: .nzb/.par2/.sfv style artifacts in a job folder must not reach
// the library under any directory placement mode, while media and wanted
// sidecars (cover art, .nfo, .cue) ride along untouched.
func TestDirectoryPlacementSkipsDownloadArtifacts(t *testing.T) {
	mkSrc := func(t *testing.T) string {
		t.Helper()
		src := filepath.Join(t.TempDir(), "job")
		if err := os.MkdirAll(filepath.Join(src, "CD1"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{
			"book.m4b", "cover.jpg", "book.nfo", "book.cue",
			"receipt.nzb", "book.vol01+02.par2", "book.sfv", "book.srr", "file_id.diz",
			filepath.Join("CD1", "track.mp3"), filepath.Join("CD1", "cd1.par2"),
		} {
			if err := os.WriteFile(filepath.Join(src, f), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return src
	}
	wantKept := []string{"book.m4b", "cover.jpg", "book.nfo", "book.cue", filepath.Join("CD1", "track.mp3")}
	wantGone := []string{"receipt.nzb", "book.vol01+02.par2", "book.sfv", "book.srr", "file_id.diz", filepath.Join("CD1", "cd1.par2")}

	check := func(t *testing.T, dst string) {
		t.Helper()
		for _, f := range wantKept {
			if _, err := os.Stat(filepath.Join(dst, f)); err != nil {
				t.Errorf("%s missing from destination: %v", f, err)
			}
		}
		for _, f := range wantGone {
			if _, err := os.Stat(filepath.Join(dst, f)); err == nil {
				t.Errorf("download artifact %s reached the library", f)
			}
		}
	}

	t.Run("hardlink", func(t *testing.T) {
		src, dst := mkSrc(t), filepath.Join(t.TempDir(), "lib")
		if err := HardlinkDir(src, dst); err != nil {
			t.Fatalf("HardlinkDir: %v", err)
		}
		check(t, dst)
	})
	t.Run("copy", func(t *testing.T) {
		src, dst := mkSrc(t), filepath.Join(t.TempDir(), "lib")
		if err := CopyDirCtx(t.Context(), src, dst); err != nil {
			t.Fatalf("CopyDirCtx: %v", err)
		}
		check(t, dst)
		// Copy mode must leave the source intact, artifacts included.
		if _, err := os.Stat(filepath.Join(src, "receipt.nzb")); err != nil {
			t.Error("copy mode must not touch the source's artifacts")
		}
	})
	t.Run("move-rename-fastpath", func(t *testing.T) {
		// src and dst share t.TempDir's filesystem, so the move takes the
		// os.Rename fast path; artifacts ride along and must be swept after.
		// MoveDownloadDirCtx is what a download import uses; MoveDirCtx is the
		// library-internal move and leaves such files alone.
		base := t.TempDir()
		src := filepath.Join(base, "job")
		if err := os.MkdirAll(filepath.Join(src, "CD1"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{
			"book.m4b", "cover.jpg", "book.nfo", "book.cue",
			"receipt.nzb", "book.vol01+02.par2", "book.sfv", "book.srr", "file_id.diz",
			filepath.Join("CD1", "track.mp3"), filepath.Join("CD1", "cd1.par2"),
		} {
			if err := os.WriteFile(filepath.Join(src, f), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		dst := filepath.Join(base, "lib", "job")
		if err := MoveDownloadDirCtx(t.Context(), src, dst); err != nil {
			t.Fatalf("MoveDownloadDirCtx: %v", err)
		}
		check(t, dst)
		if _, err := os.Stat(src); err == nil {
			t.Error("move mode must consume the source")
		}
	})
}
