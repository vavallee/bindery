package importer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/db"
)

// a single-file audiobook loose in an author folder (the flat
// Author/Title.m4b layout the library scan special-cases in flatAudioDir,
// #1985) becomes a FOLDER unit whose folder is the author folder.
func TestGroupUnmatched_FlatAudioInAuthorFolderIsAFileUnit(t *testing.T) {
	root := t.TempDir()
	authorDir := filepath.Join(root, "Kari Nordmann")
	files := []unmatchedScanFile{audioFile(filepath.Join(authorDir, "Fjellvinden.m4b"), "Fjellvinden")}
	groups, _ := groupUnmatched(files, []string{root})
	if len(groups) != 1 {
		t.Fatalf("groups = %d", len(groups))
	}
	u := groups[0].unit
	t.Logf("unit kind=%s path=%s members=%v", u.UnitKind, u.UnitPath, u.MemberPaths)
	if u.UnitKind == db.UnmatchedKindFolder && u.UnitPath == authorDir {
		t.Fatalf("flat audio file became a folder unit on the AUTHOR folder %s", authorDir)
	}
}

// Layouts that hold one book per folder keep their folder unit, and folders
// that hold several books give one file unit per book.
func TestGroupUnmatched_FolderUnitOnlyWhenTheFolderIsOneBook(t *testing.T) {
	root := t.TempDir()
	j := func(parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }
	tests := []struct {
		name     string
		files    []string
		wantKind []string // per group in path order
	}{
		{"book folder of tracks", []string{j("A", "Dune", "Part 001.mp3"), j("A", "Dune", "Part 002.mp3")}, []string{"folder"}},
		{"book folder with one m4b", []string{j("A", "Dune", "Dune.m4b")}, []string{"folder"}},
		{"disc folders", []string{j("A", "Dune", "CD1", "01.mp3"), j("A", "Dune", "CD2", "01.mp3")}, []string{"folder"}},
		{"first level folder of tracks", []string{j("Dune", "Part 001.mp3"), j("Dune", "Part 002.mp3")}, []string{"folder"}},
		{"lone file in author folder", []string{j("A", "Dune.m4b")}, []string{"file"}},
		{"several books loose in author folder", []string{j("A", "Dune.m4b"), j("A", "Emma.m4b")}, []string{"file", "file"}},
		{"series folder of single file books", []string{j("A", "Mistborn", "The Final Empire.m4b"), j("A", "Mistborn", "The Well of Ascension.m4b")}, []string{"file", "file"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var files []unmatchedScanFile
			for _, p := range tc.files {
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
				files = append(files, audioFile(p, filepath.Base(p)))
			}
			groups, _ := groupUnmatched(files, []string{root})
			if len(groups) != len(tc.wantKind) {
				t.Fatalf("groups = %d, want %d", len(groups), len(tc.wantKind))
			}
			for i, g := range groups {
				if string(g.unit.UnitKind) != tc.wantKind[i] {
					t.Errorf("group %d (%s): kind = %s, want %s", i, g.unit.UnitPath, g.unit.UnitKind, tc.wantKind[i])
				}
			}
		})
	}
}
