package soulseek

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/downloader/slskd"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
)

func share(files ...string) []slskd.SearchResponse {
	resp := slskd.SearchResponse{Username: "peer", HasFreeUploadSlot: true}
	for i, f := range files {
		resp.Files = append(resp.Files, file(f, int64(1000+i)))
	}
	return []slskd.SearchResponse{resp}
}

type wantCand struct {
	title string
	files int
}

// sameSize is share with one size for every file, so the order a peer lists
// them in cannot change anything but the order.
func sameSize(files ...string) []slskd.SearchResponse {
	r := share(files...)
	for i := range r[0].Files {
		r[0].Files[i].Size = 1000
	}
	return r
}

func gotCands(rs []newznab.SearchResult) []wantCand {
	var out []wantCand
	for _, r := range rs {
		out = append(out, wantCand{r.Title, r.Soulseek.FileCount})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].title < out[j].title })
	return out
}

// TestCandidateShapes pins what one peer's listing becomes: which files form a
// candidate and what it is called. The listings are the shapes real shares
// have.
func TestCandidateShapes(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		media string
		w     Wanted
		want  []wantCand
	}{
		{
			name: "multi disc folders with distinct track names are one candidate named after the book folder",
			files: []string{
				`Audiobooks\Project Hail Mary - Andy Weir\CD1\Project Hail Mary CD1 01.mp3`,
				`Audiobooks\Project Hail Mary - Andy Weir\CD1\Project Hail Mary CD1 02.mp3`,
				`Audiobooks\Project Hail Mary - Andy Weir\CD2\Project Hail Mary CD2 01.mp3`,
				`Audiobooks\Project Hail Mary - Andy Weir\CD2\Project Hail Mary CD2 02.mp3`,
			},
			want: []wantCand{{"Project Hail Mary - Andy Weir [MP3]", 4}},
		},
		{
			name: "Disc 1 of 2 and Part 2 style folders merge too",
			files: []string{
				`Dune\Disc 1 of 2\01 - Dune part one.mp3`, `Dune\Disc 1 of 2\02 - Dune part two.mp3`,
				`Dune\Disc 2 of 2\03 - Dune part three.mp3`,
			},
			want: []wantCand{{"Dune [MP3]", 3}},
		},
		{
			name: "disc folders with identical track names cannot share one destination, so they stay separate and say which disc",
			files: []string{
				`Project Hail Mary - Andy Weir\CD1\01.mp3`, `Project Hail Mary - Andy Weir\CD1\02.mp3`,
				`Project Hail Mary - Andy Weir\CD2\01.mp3`, `Project Hail Mary - Andy Weir\CD2\02.mp3`,
			},
			want: []wantCand{
				{"Project Hail Mary - Andy Weir (CD1) [MP3]", 2},
				{"Project Hail Mary - Andy Weir (CD2) [MP3]", 2},
			},
		},
		{
			name: "author named folder with three ebooks is three candidates",
			files: []string{
				`Frank Herbert\Dune.epub`, `Frank Herbert\Dune Messiah.epub`, `Frank Herbert\Children of Dune.epub`,
			},
			want: []wantCand{{"Children of Dune [EPUB]", 1}, {"Dune Messiah [EPUB]", 1}, {"Dune [EPUB]", 1}},
		},
		{
			name: "author named folder with three single file audiobooks is three candidates",
			files: []string{
				`Frank Herbert\Dune.m4b`, `Frank Herbert\Dune Messiah.m4b`, `Frank Herbert\Children of Dune.m4b`,
			},
			want: []wantCand{{"Children of Dune [M4B]", 1}, {"Dune Messiah [M4B]", 1}, {"Dune [M4B]", 1}},
		},
		{
			name: "numbered m4b files of a series are separate books, not tracks",
			files: []string{
				`Frank Herbert\01 - Dune.m4b`, `Frank Herbert\02 - Dune Messiah.m4b`,
			},
			want: []wantCand{{"01 - Dune [M4B]", 1}, {"02 - Dune Messiah [M4B]", 1}},
		},
		{
			name: "author named folder with unnumbered mp3 books is one candidate per book",
			files: []string{
				`Frank Herbert\Dune.mp3`, `Frank Herbert\Dune Messiah.mp3`, `Frank Herbert\Children of Dune.mp3`,
			},
			w:    Wanted{Title: "Dune", Author: "Frank Herbert"},
			want: []wantCand{{"Children of Dune [MP3]", 1}, {"Dune Messiah [MP3]", 1}, {"Dune [MP3]", 1}},
		},
		{
			name: "numbered tracks in one folder stay one candidate",
			files: []string{
				`Dune\01 - Opening.mp3`, `Dune\02 - The Spice.mp3`, `Dune\03 - Arrakis.mp3`,
			},
			want: []wantCand{{"Dune [MP3]", 3}},
		},
		{
			name:  "tracks named after the book with a counter stay one candidate",
			files: []string{`Dune\Dune 01.mp3`, `Dune\Dune 02.mp3`, `Dune\Dune 03.mp3`},
			want:  []wantCand{{"Dune [MP3]", 3}},
		},
		{
			name: "disc folders under an author folder keep the book folder as the name",
			files: []string{
				`Frank Herbert\Dune\CD1\Dune CD1 01.mp3`, `Frank Herbert\Dune\CD2\Dune CD2 01.mp3`,
				`Frank Herbert\Dune Messiah\CD1\Messiah CD1 01.mp3`,
			},
			want: []wantCand{{"Messiah CD1 01 [MP3]", 1}, {"Dune [MP3]", 2}},
		},
		{
			name:  "a single track named only by a counter takes the folder name",
			files: []string{`Project Hail Mary - Andy Weir\01.m4b`},
			want:  []wantCand{{"Project Hail Mary - Andy Weir [M4B]", 1}},
		},
		{
			name:  "numbered ebook volumes in one folder are one candidate each, never merged as parts",
			files: []string{`Dune Chronicles\Dune 1.epub`, `Dune Chronicles\Dune 2.epub`},
			want:  []wantCand{{"Dune 1 [EPUB]", 1}, {"Dune 2 [EPUB]", 1}},
		},
		{
			name: "descriptive track names across two discs stay one candidate, never one per track named as the book",
			files: []string{
				`Dune - Frank Herbert\CD1\Intro.mp3`, `Dune - Frank Herbert\CD1\Spice.mp3`, `Dune - Frank Herbert\CD2\Outro.mp3`,
			},
			w:    Wanted{Title: "Dune", Author: "Frank Herbert"},
			want: []wantCand{{"Dune - Frank Herbert [MP3]", 3}},
		},
		{
			name: "chapters with unnumbered titles are one book",
			files: []string{
				`Harry Potter and the Philosopher's Stone - J.K. Rowling\The Boy Who Lived.mp3`,
				`Harry Potter and the Philosopher's Stone - J.K. Rowling\The Vanishing Glass.mp3`,
				`Harry Potter and the Philosopher's Stone - J.K. Rowling\The Letters from No One.mp3`,
			},
			w:    Wanted{Title: "Harry Potter and the Philosopher's Stone", Author: "J.K. Rowling"},
			want: []wantCand{{"Harry Potter and the Philosopher's Stone - J.K. Rowling [MP3]", 3}},
		},
		{
			name:  "chapters with unnumbered titles are one book without a wanted book too",
			files: []string{`Harry Potter 1\The Boy Who Lived.mp3`, `Harry Potter 1\The Vanishing Glass.mp3`},
			want:  []wantCand{{"Harry Potter 1 [MP3]", 2}},
		},
		{
			name:  "spelled out chapter numbers are one book",
			files: []string{`Dune - Frank Herbert\Chapter One.mp3`, `Dune - Frank Herbert\Chapter Two.mp3`},
			w:     Wanted{Title: "Dune", Author: "Frank Herbert"},
			want:  []wantCand{{"Dune - Frank Herbert [MP3]", 2}},
		},
		{
			name:  "a folder named for neither the wanted author nor title is one candidate",
			files: []string{`Audiobooks\Dune.mp3`, `Audiobooks\Dune Messiah.mp3`},
			w:     Wanted{Title: "Dune", Author: "Frank Herbert"},
			want:  []wantCand{{"Audiobooks [MP3]", 2}},
		},
		{
			name:  "an author folder with no wanted book to say so is one candidate",
			files: []string{`Frank Herbert\Dune.mp3`, `Frank Herbert\Dune Messiah.mp3`},
			want:  []wantCand{{"Frank Herbert [MP3]", 2}},
		},
		{
			name:  "a lone mp3 named only by a counter keeps its own name",
			files: []string{`Project Hail Mary - Andy Weir\01.mp3`},
			want:  []wantCand{{"01 [MP3]", 1}},
		},
		{
			name: "discs that reuse the same track numbers are not merged, they would interleave",
			files: []string{
				`Dune - Frank Herbert\CD1\01 Intro.mp3`, `Dune - Frank Herbert\CD1\02 Spice.mp3`,
				`Dune - Frank Herbert\CD2\01 Sandworm.mp3`, `Dune - Frank Herbert\CD2\02 Outro.mp3`,
			},
			want: []wantCand{{"Dune - Frank Herbert (CD1) [MP3]", 2}, {"Dune - Frank Herbert (CD2) [MP3]", 2}},
		},
		{
			name: "volume and book folders are different books, not discs",
			files: []string{
				`Dune Chronicles\Volume 1\Dune 01.mp3`, `Dune Chronicles\Volume 1\Dune 02.mp3`,
				`Dune Chronicles\Book 2\Messiah 01.mp3`, `Dune Chronicles\Book 2\Messiah 02.mp3`,
			},
			want: []wantCand{{"Volume 1 [MP3]", 2}, {"Book 2 [MP3]", 2}},
		},
		{
			name:  "spelled part markers in m4b names are one book",
			files: []string{`Dune\Dune Part One.m4b`, `Dune\Dune Part Two.m4b`},
			w:     Wanted{Title: "Dune", Author: "Frank Herbert"},
			want:  []wantCand{{"Dune [M4B]", 2}},
		},
		{
			name:  "roman part markers are one book",
			files: []string{`Dune\Dune Pt I.m4b`, `Dune\Dune Pt II.m4b`},
			want:  []wantCand{{"Dune [M4B]", 2}},
		},
		{
			name:  "lettered disc markers are one book",
			files: []string{`Dune\Dune Disc A.m4b`, `Dune\Dune Disc B.m4b`},
			want:  []wantCand{{"Dune [M4B]", 2}},
		},
		{
			name:  "spelled volumes of a series are separate books, not parts",
			files: []string{`Dune\Dune Volume One.m4b`, `Dune\Dune Volume Two.m4b`},
			want:  []wantCand{{"Dune Volume One [M4B]", 1}, {"Dune Volume Two [M4B]", 1}},
		},
		{
			name:  "numbered volumes of a series are separate books, not parts",
			files: []string{`Dune\Dune Vol 1.m4b`, `Dune\Dune Vol 2.m4b`},
			want:  []wantCand{{"Dune Vol 1 [M4B]", 1}, {"Dune Vol 2 [M4B]", 1}},
		},
		{
			name:  "a book beside its second volume are two books",
			files: []string{`Dune\Dune.m4b`, `Dune\Dune Vol 2.m4b`},
			want:  []wantCand{{"Dune [M4B]", 1}, {"Dune Vol 2 [M4B]", 1}},
		},
		{
			name:  "part markers in an author folder stay one book",
			files: []string{`Frank Herbert\Dune - Part One.mp3`, `Frank Herbert\Dune - Part Two.mp3`},
			w:     Wanted{Title: "Dune", Author: "Frank Herbert"},
			want:  []wantCand{{"Frank Herbert [MP3]", 2}},
		},
		{
			name: "spelled disc folders belong to their book",
			files: []string{
				`Dune - Frank Herbert\Disc One\Intro.mp3`, `Dune - Frank Herbert\Disc Two\Outro.mp3`,
			},
			want: []wantCand{{"Dune - Frank Herbert [MP3]", 2}},
		},
		{
			name:  "ebooks in one folder are one candidate each",
			files: []string{`Dune\Dune.epub`, `Dune\Dune (retail).epub`},
			want:  []wantCand{{"Dune (retail) [EPUB]", 1}, {"Dune [EPUB]", 1}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := gotCands(ReleasesFor("S", share(c.files...), c.media, c.w))
			want := append([]wantCand(nil), c.want...)
			sort.Slice(want, func(i, j int) bool { return want[i].title < want[j].title })
			if len(got) != len(want) {
				t.Fatalf("got %+v, want %+v", got, want)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Errorf("candidate %d = %+v, want %+v (all: %+v)", i, got[i], want[i], got)
				}
			}
		})
	}
}

// A merged multi disc candidate must carry every file, the summed size, and a
// download address that asks slskd for all of them in the one batch.
func TestMergedCandidateCarriesEveryFile(t *testing.T) {
	files := []string{
		`Project Hail Mary - Andy Weir\CD1\PHM CD1 01.mp3`, `Project Hail Mary - Andy Weir\CD1\PHM CD1 02.mp3`,
		`Project Hail Mary - Andy Weir\CD2\PHM CD2 01.mp3`,
	}
	got := ReleasesFor("S", share(files...), "", Wanted{})
	if len(got) != 1 {
		t.Fatalf("got %d candidates, want 1: %+v", len(got), gotCands(got))
	}
	r := got[0]
	if r.Size != 1000+1001+1002 || r.Soulseek.FileCount != 3 {
		t.Errorf("size=%d files=%d", r.Size, r.Soulseek.FileCount)
	}
	g, err := slskd.DecodeGrab(r.NZBURL)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range g.Files {
		names = append(names, f.Filename)
	}
	sort.Strings(names)
	if strings.Join(names, "|") != strings.Join(files, "|") {
		t.Errorf("grab files = %v, want %v", names, files)
	}
}

// A merged candidate that would exceed what one download may hold falls back to
// the per disc candidates instead of vanishing.
func TestMergedCandidateOverTheFileCapFallsBackPerDisc(t *testing.T) {
	var files []string
	for i := 0; i < slskd.MaxGrabFiles/2+1; i++ {
		files = append(files, `Book - Author\CD1\Book CD1 `+itoa(i)+`.mp3`, `Book - Author\CD2\Book CD2 `+itoa(i)+`.mp3`)
	}
	got := ReleasesFor("S", share(files...), "", Wanted{})
	if len(got) != 2 {
		t.Fatalf("got %d candidates, want the 2 per disc ones: %+v", len(got), gotCands(got))
	}
	for _, r := range got {
		if !strings.Contains(r.Title, "(CD1)") && !strings.Contains(r.Title, "(CD2)") {
			t.Errorf("part candidate title %q does not name its disc", r.Title)
		}
	}
}

func itoa(i int) string {
	const d = "0123456789"
	if i < 10 {
		return string(d[i])
	}
	return itoa(i/10) + string(d[i%10])
}

// A three book author folder must never produce one candidate that a book
// search could take for the wanted book. Run through the real search path.
func TestAuthorFolderOffersEachBookAlone(t *testing.T) {
	f := &fakeSearcher{resp: share(
		`Frank Herbert\Dune.epub`, `Frank Herbert\Dune Messiah.epub`, `Frank Herbert\Children of Dune.epub`,
		`Frank Herbert\Dune\Frank Herbert - Dune.epub`,
	)}
	src := &Source{name: "Soulseek", client: f}
	got := indexer.NewSearcher().SearchBook(indexer.WithSources(context.Background(), src), nil,
		indexer.MatchCriteria{Title: "Dune", Author: "Frank Herbert", MediaType: models.MediaTypeEbook})
	if len(got) == 0 {
		t.Fatal("the wanted book was not offered")
	}
	for _, r := range got {
		if r.Soulseek.FileCount != 1 {
			t.Errorf("candidate %q holds %d files; a multi book folder reached the results", r.Title, r.Soulseek.FileCount)
		}
		if strings.HasPrefix(r.Title, "Frank Herbert [") {
			t.Errorf("the author folder became a candidate: %q", r.Title)
		}
	}
}

// After the change the wanted book is still found, whichever way the peer
// ordered the folder name, and the candidate says who the author is.
func TestWantedBookStillMatchesInEveryNaming(t *testing.T) {
	names := []string{
		`Andy Weir - Project Hail Mary`,
		`Project Hail Mary - Andy Weir`,
		`Project Hail Mary (Andy Weir)`,
		`Andy_Weir_Project_Hail_Mary`,
		`Weir, Andy - Project Hail Mary (2021) [64kbps] [M4B]`,
	}
	for _, n := range names {
		t.Run(n, func(t *testing.T) {
			f := &fakeSearcher{resp: share(`Audio\`+n+`\01.m4b`, `Audio\`+n+`\02.m4b`)}
			// m4b tracks counted 01, 02 stay one candidate named by the folder.
			src := &Source{name: "Soulseek", client: f}
			got := indexer.NewSearcher().SearchBook(indexer.WithSources(context.Background(), src), nil,
				indexer.MatchCriteria{Title: "Project Hail Mary", Author: "Andy Weir", MediaType: models.MediaTypeAudiobook})
			if len(got) != 1 {
				t.Fatalf("got %d results, want the one candidate: %+v", len(got), got)
			}
			if got[0].BookTitle != "Project Hail Mary" || !strings.Contains(strings.ToLower(got[0].Author), "weir") {
				t.Errorf("author=%q title=%q", got[0].Author, got[0].BookTitle)
			}
		})
	}
}

// The multi disc audiobook used to reach a book search as two candidates named
// "CD1 [MP3]" and "CD2 [MP3]", which the relevance filter set aside. It is now
// one candidate the wanted book matches.
func TestMultiDiscAudiobookIsOneMatchingCandidate(t *testing.T) {
	f := &fakeSearcher{resp: share(
		`Audiobooks\Project Hail Mary - Andy Weir\CD1\PHM CD1 01.mp3`, `Audiobooks\Project Hail Mary - Andy Weir\CD1\PHM CD1 02.mp3`,
		`Audiobooks\Project Hail Mary - Andy Weir\CD2\PHM CD2 01.mp3`, `Audiobooks\Project Hail Mary - Andy Weir\CD2\PHM CD2 02.mp3`,
	)}
	src := &Source{name: "Soulseek", client: f}
	got := indexer.NewSearcher().SearchBook(indexer.WithSources(context.Background(), src), nil,
		indexer.MatchCriteria{Title: "Project Hail Mary", Author: "Andy Weir", MediaType: models.MediaTypeAudiobook})
	if len(got) != 1 || got[0].Soulseek.FileCount != 4 {
		t.Fatalf("got %+v, want one four file candidate", gotCands(got))
	}
	if got[0].Author != "Andy Weir" || got[0].BookTitle != "Project Hail Mary" {
		t.Errorf("author=%q title=%q", got[0].Author, got[0].BookTitle)
	}
}

// Discs are offered in disc order and tracks in natural order, whatever order
// the peer listed them in.
func TestMergedCandidateKeepsDiscOrder(t *testing.T) {
	files := []string{
		`Book - Author\CD10\Book CD10 01.mp3`, `Book - Author\CD2\Book CD2 02.mp3`, `Book - Author\CD2\Book CD2 01.mp3`,
		`Book - Author\CD1\Book CD1 10.mp3`, `Book - Author\CD1\Book CD1 2.mp3`, `Book - Author\CD1\Book CD1 1.mp3`,
	}
	got := ReleasesFor("S", share(files...), "", Wanted{})
	if len(got) != 1 {
		t.Fatalf("got %+v", gotCands(got))
	}
	g, err := slskd.DecodeGrab(got[0].NZBURL)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`Book - Author\CD1\Book CD1 1.mp3`, `Book - Author\CD1\Book CD1 2.mp3`, `Book - Author\CD1\Book CD1 10.mp3`,
		`Book - Author\CD2\Book CD2 01.mp3`, `Book - Author\CD2\Book CD2 02.mp3`,
		`Book - Author\CD10\Book CD10 01.mp3`,
	}
	for i, f := range g.Files {
		if f.Filename != want[i] {
			t.Fatalf("file %d = %q, want %q (all %v)", i, f.Filename, want[i], g.Files)
		}
	}
}

// One peer with a very large flat library must not push the wanted book, or
// another peer's copy, out of the capped list.
func TestOnePeerCannotCrowdOutTheWantedBook(t *testing.T) {
	var big []string
	for i := 0; i < 400; i++ {
		big = append(big, `Frank Herbert\Book `+itoa(i)+`.epub`)
	}
	big = append(big, `Frank Herbert\Dune\Frank Herbert - Dune.epub`)
	a := share(big...)[0]
	a.Username = "big"
	b := share(`Dune\Frank Herbert - Dune.epub`)[0]
	b.Username = "small"
	b.QueueLength = 50
	w := Wanted{Title: "Dune", Author: "Frank Herbert"}
	for name, resp := range map[string][]slskd.SearchResponse{"both peers": {a, b}, "big peer alone": {a}} {
		got := ReleasesFor("S", resp, "", w)
		found := map[string]bool{}
		for _, r := range got {
			if r.Title == "Frank Herbert - Dune [EPUB]" {
				found[r.Soulseek.Username] = true
			}
		}
		if !found["big"] || (name == "both peers" && !found["small"]) {
			t.Errorf("%s: wanted book lost from %d results, found %v", name, len(got), found)
		}
		if len(got) > maxPerPeer*len(resp) {
			t.Errorf("%s: %d results exceed the per peer cap", name, len(got))
		}
	}
}

func TestSingleFileAuthorAndTitleLoseTheExtension(t *testing.T) {
	cases := map[string][2]string{
		`d\Andy Weir - Project Hail Mary.epub`: {"Andy Weir", "Project Hail Mary"},
		`d\Project Hail Mary - Andy Weir.epub`: {"Andy Weir", "Project Hail Mary"},
		`d\Project Hail Mary.epub`:             {"", "Project Hail Mary"},
	}
	for f, want := range cases {
		got := ReleasesFor("S", share(f), "", phm)
		if len(got) != 1 || got[0].Author != want[0] || got[0].BookTitle != want[1] {
			t.Errorf("%s: %+v", f, got)
		}
	}
}

// With more candidates from one peer than the cap, the ones that match the
// wanted book best stay, whatever order the peer listed them in.
func TestPerPeerCapKeepsTheBestMatches(t *testing.T) {
	var files []string
	for i := 0; i < 40; i++ {
		files = append(files, `Editions\Dune Edition `+itoa(i)+`.epub`)
	}
	for i := 0; i < 30; i++ {
		files = append(files, `Editions\Zz `+itoa(i)+`.epub`)
	}
	files = append(files, `Editions\Dune.epub`, `Editions\Frank Herbert - Dune.epub`)
	w := Wanted{Title: "Dune", Author: "Frank Herbert"}
	got := ReleasesFor("S", sameSize(files...), "", w)
	have := map[string]bool{}
	for _, r := range got {
		have[r.Title] = true
	}
	for title := range have {
		if !strings.Contains(title, "Dune") {
			t.Errorf("%q kept ahead of a title that matches the wanted book", title)
		}
	}
	if len(got) != maxPerPeer || !have["Dune [EPUB]"] || !have["Frank Herbert - Dune [EPUB]"] {
		t.Errorf("got %d, exact matches kept: %v", len(got), have)
	}
	// Reversing the listing keeps the same set.
	rev := make([]string, len(files))
	for i, f := range files {
		rev[len(files)-1-i] = f
	}
	got2 := ReleasesFor("S", sameSize(rev...), "", w)
	have2 := map[string]bool{}
	for _, r := range got2 {
		have2[r.Title] = true
	}
	for k := range have {
		if !have2[k] {
			t.Errorf("%q kept for one listing order but not the other", k)
		}
	}
}

// Without a wanted title the cap is still deterministic.
func TestPerPeerCapWithoutWantedBookIsDeterministic(t *testing.T) {
	var files, rev []string
	for i := 0; i < 40; i++ {
		files = append(files, `Lib\Book `+itoa(i)+`.epub`)
	}
	for i := len(files) - 1; i >= 0; i-- {
		rev = append(rev, files[i])
	}
	a, b := gotCands(ReleasesFor("S", sameSize(files...), "", Wanted{})), gotCands(ReleasesFor("S", sameSize(rev...), "", Wanted{}))
	if len(a) != maxPerPeer || len(b) != maxPerPeer {
		t.Fatalf("got %d and %d", len(a), len(b))
	}
	for i := range a {
		if a[i].title != b[i].title {
			t.Fatalf("different sets: %v vs %v", a[i], b[i])
		}
	}
}

func TestScoringAndNumberReuseHelpers(t *testing.T) {
	if got := titleScore("Dune", "Dune"); got != 2 {
		t.Errorf("exact title scored %d, want 2", got)
	}
	if got := titleScore("Dune Messiah", "Dune"); got != 1 {
		t.Errorf("longer title scored %d, want 1", got)
	}
	if got := authorScore("Frank Herbert", "Frank Herbert"); got != 2 {
		t.Errorf("full author scored %d, want 2", got)
	}
	if got := authorScore("Herbert", "Frank Herbert"); got != 1 {
		t.Errorf("surname scored %d, want 1", got)
	}
	es := []entry{
		{dir: "CD1", path: "CD1/1 a.mp3"},
		{dir: "CD2", path: "CD2/01 b.mp3"},
	}
	if !discsReuseNumbers(es) {
		t.Error("1 and 01 on two discs were not seen as the same track number")
	}
}

func TestMatchOrderTieBreaks(t *testing.T) {
	w := Wanted{Title: "Dune"}
	r := func(title string, size int64) newznab.SearchResult {
		return newznab.SearchResult{Title: title, Size: size}
	}
	cases := []struct {
		name string
		a, b newznab.SearchResult
	}{
		{"exact title before a longer one", r("Dune [EPUB]", 1), r("Dune Extra [EPUB]", 9)},
		{"fewer words before more", r("Dune Extra [EPUB]", 1), r("Dune Extra More [EPUB]", 9)},
		{"larger before smaller", r("Dune Aaa [EPUB]", 9), r("Dune Aaa [EPUB]", 1)},
		{"name when all else is equal", r("Dune Aaa [EPUB]", 5), r("Dune Bbb [EPUB]", 5)},
	}
	for _, c := range cases {
		if !matchOrder(c.a, c.b, w) || matchOrder(c.b, c.a, w) {
			t.Errorf("%s: a does not sort strictly before b", c.name)
		}
	}
}

func TestStripFormatToken(t *testing.T) {
	for in, want := range map[string]string{
		"Dune [EPUB]": "Dune", "Dune": "Dune", "A [x] B": "A [x] B", "Dune - Frank Herbert [M4B]": "Dune - Frank Herbert",
	} {
		if got := stripFormatToken(in); got != want {
			t.Errorf("stripFormatToken(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTitleScoreIgnoresTheFormatToken(t *testing.T) {
	w := Wanted{Title: "Dune"}
	if got := w.titleScoreOf("Dune [EPUB]"); got != 2 {
		t.Errorf("exact title with a format token scored %d, want 2", got)
	}
}
