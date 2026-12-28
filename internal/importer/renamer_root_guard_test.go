package importer

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// emptyRenderTemplates are naming templates that render to no path of their own
// for a book with no series and no narrator (#4767). "{Series}" alone passes
// the settings page; the rest need a direct settings call.
var emptyRenderTemplates = []string{
	" ", "\t", "/", "//", ".", "./", "{Title}/..", "{Series}", "{Series}/{Narrator}",
}

// strictlyInside reports whether path is below root: not root itself, not a
// sibling such as "<root> (2)", not anything above it.
func strictlyInside(root, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func rootGuardBook() (*models.Author, *models.Book) {
	return &models.Author{Name: "Ann Author"}, &models.Book{Title: "The Title"}
}

// TestAudiobookDestDir_EmptyRenderNeverReturnsRoot: a template that renders
// empty for this book must not hand back the root, which the callers would
// turn into "<root> (2)" with UniqueDir. It gets the default layout instead.
func TestAudiobookDestDir_EmptyRenderNeverReturnsRoot(t *testing.T) {
	author, book := rootGuardBook()
	for _, rootName := range []string{"books", "books.v2"} {
		root := filepath.Join(t.TempDir(), rootName)
		if err := os.MkdirAll(root, 0o750); err != nil {
			t.Fatal(err)
		}
		want, err := NewRenamerWithAudiobook("", "").AudiobookDestDir(root, author, book, "", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, tmpl := range emptyRenderTemplates {
			t.Run(rootName+"/"+tmpl, func(t *testing.T) {
				got, err := NewRenamerWithAudiobook("", tmpl).AudiobookDestDir(root, author, book, "", "")
				if err != nil {
					if !errors.Is(err, ErrEmptyDestination) {
						t.Fatalf("err = %v, want a path inside the root or ErrEmptyDestination", err)
					}
					return
				}
				if !strictlyInside(root, got) {
					t.Fatalf("AudiobookDestDir = %q, not strictly inside root %q", got, root)
				}
				// What the import and hand off paths do next.
				if unique := UniqueDir(got); !strictlyInside(root, unique) {
					t.Fatalf("UniqueDir = %q, not strictly inside root %q", unique, root)
				}
				if got != want {
					t.Errorf("AudiobookDestDir = %q, want the default layout %q", got, want)
				}
			})
		}
	}
}

// TestDestPath_EmptyRenderNeverReturnsRoot is the ebook side. With a dot in the
// root's name the no extension guard used to be satisfied by the root itself.
func TestDestPath_EmptyRenderNeverReturnsRoot(t *testing.T) {
	author, book := rootGuardBook()
	for _, rootName := range []string{"books", "books.v2"} {
		root := filepath.Join(t.TempDir(), rootName)
		if err := os.MkdirAll(root, 0o750); err != nil {
			t.Fatal(err)
		}
		want, err := NewRenamerWithAudiobook("", "").DestPath(root, author, book, "", "", "in.epub")
		if err != nil {
			t.Fatal(err)
		}
		for _, tmpl := range emptyRenderTemplates {
			t.Run(rootName+"/"+tmpl, func(t *testing.T) {
				got, err := NewRenamerWithAudiobook(tmpl, "").DestPath(root, author, book, "", "", "in.epub")
				if err != nil {
					if !errors.Is(err, ErrEmptyDestination) {
						t.Fatalf("err = %v, want a path inside the root or ErrEmptyDestination", err)
					}
					return
				}
				if !strictlyInside(root, got) {
					t.Fatalf("DestPath = %q, not strictly inside root %q", got, root)
				}
				if got != want {
					t.Errorf("DestPath = %q, want the default layout %q", got, want)
				}
			})
		}
	}
}

// TestRootGuard_NormalTemplatesUnchanged pins templates that render a path of
// their own: the guard must not touch them, whatever the root is called.
func TestRootGuard_NormalTemplatesUnchanged(t *testing.T) {
	author := &models.Author{Name: "Frank Herbert"}
	book := &models.Book{Title: "Dune"}
	for _, root := range []string{"/x/books", "/x/books.v2"} {
		ebooks := []struct{ tmpl, series, want string }{
			{"", "", "Frank Herbert/Dune ()/Dune - Frank Herbert.epub"},
			{"{Title}.{ext}", "", "Dune.epub"},
			{"{Series}/{Title}.{ext}", "", "Dune.epub"},
			{"{Series}/{Title}.{ext}", "Dune Chronicles", "Dune Chronicles/Dune.epub"},
			{"{Author}/./{Title}.{ext}", "", "Frank Herbert/Dune.epub"},
			{"{Title}.kepub", "", "Dune.kepub"},
		}
		for _, tc := range ebooks {
			got, err := NewRenamerWithAudiobook(tc.tmpl, "").DestPath(root, author, book, tc.series, "", "in.epub")
			if want := filepath.Join(root, tc.want); err != nil || got != want {
				t.Errorf("DestPath(%q, %q) = %q, %v; want %q", root, tc.tmpl, got, err, want)
			}
		}
		// Still refused for the reason they always were, not rescued by the
		// fallback: these render a name, just not a usable one.
		for _, tmpl := range []string{"{Title}", "{Author}/{Title}", "{Title}{ext}", "{Title}."} {
			if _, err := NewRenamerWithAudiobook(tmpl, "").DestPath(root, author, book, "", "", "in.epub"); !errors.Is(err, ErrEbookNoExtension) {
				t.Errorf("DestPath(%q, %q) err = %v, want ErrEbookNoExtension", root, tmpl, err)
			}
		}
		// A series only template is a real choice for a book that has one.
		if _, err := NewRenamerWithAudiobook("{Series}", "").DestPath(root, author, book, "Dune Chronicles", "", "in.epub"); !errors.Is(err, ErrEbookNoExtension) {
			t.Errorf("DestPath(%q, {Series}) with a series err = %v, want ErrEbookNoExtension", root, err)
		}
		// A file with no extension to recover is refused before any fallback.
		if _, err := NewRenamerWithAudiobook("{Series}", "").DestPath(root, author, book, "", "", "/nonexistent/none"); !errors.Is(err, ErrEbookNoExtension) {
			t.Errorf("DestPath(%q) for a source with no extension err = %v, want ErrEbookNoExtension", root, err)
		}

		audio := []struct{ tmpl, series, want string }{
			{"", "", "Frank Herbert/Dune ()"},
			{"{Title}", "", "Dune"},
			{"{Series}", "Dune Chronicles", "Dune Chronicles"},
			{"{Series}/{Title}", "", "Dune"},
			{"{Author}/{Series}/{Title}", "Dune Chronicles", "Frank Herbert/Dune Chronicles/Dune"},
		}
		for _, tc := range audio {
			got, err := NewRenamerWithAudiobook("", tc.tmpl).AudiobookDestDir(root, author, book, tc.series, "")
			if want := filepath.Join(root, tc.want); err != nil || got != want {
				t.Errorf("AudiobookDestDir(%q, %q) = %q, %v; want %q", root, tc.tmpl, got, err, want)
			}
		}
		// Escapes are still refused, and not as an empty destination.
		for _, tmpl := range []string{"..", "../x", "{Title}/../.."} {
			if got, err := NewRenamerWithAudiobook("", tmpl).AudiobookDestDir(root, author, book, "", ""); err == nil || errors.Is(err, ErrEmptyDestination) {
				t.Errorf("AudiobookDestDir(%q, %q) = %q, %v; want the escape error", root, tmpl, got, err)
			}
		}
	}
}

// TestRootGuard_FallbackAlsoEmpty: a fallback that lands on the root as well is
// refused with the sentinel rather than returned. The built-in defaults cannot
// render empty, so this swaps in one that does.
func TestRootGuard_FallbackAlsoEmpty(t *testing.T) {
	author, book := rootGuardBook()
	for _, root := range []string{"/x/books", "/x/books.v2"} {
		r := NewRenamerWithAudiobook("{Series}", "{Series}")
		r.ebookFallback, r.audiobookFallback = ".", "{Narrator}"
		if got, err := r.AudiobookDestDir(root, author, book, "", ""); !errors.Is(err, ErrEmptyDestination) || got != "" {
			t.Errorf("AudiobookDestDir(%q) = %q, %v; want ErrEmptyDestination", root, got, err)
		}
		if got, err := r.DestPath(root, author, book, "", "", "in.epub"); !errors.Is(err, ErrEmptyDestination) || got != "" {
			t.Errorf("DestPath(%q) = %q, %v; want ErrEmptyDestination", root, got, err)
		}
	}
}

// TestRootGuard_FallbackWarnsOnce: the fallback is logged once, with the
// template and the title quoted so neither can break the line in two.
func TestRootGuard_FallbackWarnsOnce(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	author := &models.Author{Name: "Ann Author"}
	book := &models.Book{Title: "Line one\nlevel=ERROR forged"}
	if _, err := NewRenamerWithAudiobook("", "{Series}").AudiobookDestDir("/x/books", author, book, "", ""); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if n := strings.Count(out, "\n"); n != 1 {
		t.Fatalf("logged %d lines, want 1:\n%s", n, out)
	}
	for _, want := range []string{"level=WARN", "{Series}", "Line one", defaultAudiobookTemplate} {
		if !strings.Contains(out, want) {
			t.Errorf("log line %q does not contain %q", out, want)
		}
	}

	// A template that renders a folder says nothing.
	buf.Reset()
	if _, err := NewRenamerWithAudiobook("", "{Title}").AudiobookDestDir("/x/books", author, book, "", ""); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Errorf("a normal template logged: %s", buf.String())
	}
}

// TestImport_AudiobookEmptyTemplate_StaysInsideRoot runs a real import with the
// audiobook template "{Series}" for a book in no series. The folder must land
// inside the audiobook root, and nothing may appear beside the root (#4767).
func TestImport_AudiobookEmptyTemplate_StaysInsideRoot(t *testing.T) {
	f := newPathOwnedFixture(t, models.MediaTypeAudiobook)
	ctx := context.Background()
	if err := f.settings.Set(ctx, "naming_template_audiobook", "{Series}"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, "Defiance of the Fall 3.m4b"), make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "audio.v2")
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	f.scanner.audiobookDir = root

	f.importDownload(t)

	beside, err := os.ReadDir(filepath.Dir(root))
	if err != nil {
		t.Fatal(err)
	}
	if len(beside) != 1 {
		names := make([]string, 0, len(beside))
		for _, e := range beside {
			names = append(names, e.Name())
		}
		t.Errorf("import left %q beside the root, want only %q", names, filepath.Base(root))
	}
	want, err := NewRenamerWithAudiobook("", "").AudiobookDestDir(root, f.author, f.right, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if placed, _ := filepath.Glob(filepath.Join(want, "*.m4b")); len(placed) != 1 {
		t.Errorf("audiobook not at the default layout %q: found %q", want, placed)
	}
	book, err := f.books.GetByID(ctx, f.right.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strictlyInside(root, book.AudiobookFilePath) {
		t.Errorf("tracked audiobook path %q is not strictly inside root %q", book.AudiobookFilePath, root)
	}
}

// TestReorganize_AudiobookEmptyTemplate_ProposesInsideRoot: Reorganize asks the
// same renamer, so its proposal for such a book is the default layout inside
// the root, never "<root> (2)".
func TestReorganize_AudiobookEmptyTemplate_ProposesInsideRoot(t *testing.T) {
	f := newPathOwnedFixture(t, models.MediaTypeAudiobook)
	ctx := context.Background()
	if err := f.settings.Set(ctx, "naming_template_audiobook", "{Series}"); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "audio.v2")
	current := filepath.Join(root, "somewhere", "old folder")
	if err := os.MkdirAll(current, 0o750); err != nil {
		t.Fatal(err)
	}
	f.scanner.audiobookDir = root

	proposed, status, msg := f.scanner.proposedPathFor(ctx, f.right, f.author, "", "", models.BookFile{
		BookID: f.right.ID, Format: models.MediaTypeAudiobook, Path: current,
	})
	want, err := NewRenamerWithAudiobook("", "").AudiobookDestDir(root, f.author, f.right, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if proposed != want || !strictlyInside(root, proposed) {
		t.Errorf("proposed = %q (status %q, %q), want %q", proposed, status, msg, want)
	}
}
