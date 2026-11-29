package indexer

import (
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/indexer/newznab"
)

// TestVideoMarkerGuardAudiobookEvidence pins #4206: WEB-DL and WEBRip alone do
// not decide, audiobook evidence rescues a release whose only video marker is
// one of those, and every other video marker still drops it.
func TestVideoMarkerGuardAudiobookEvidence(t *testing.T) {
	cases := []struct {
		title, category string
		keep            bool
	}{
		// Audiobooks that must pass.
		{"Michael.Katz.Krefeld.Nattens.Udyr.2020.DANISH.AUDIOBOOK.WEB-DL-PiTBULL", "3030", true},
		{"Michael.Katz.Krefeld.Nattens.Udyr.2020.DANiSH.AUDiOBOOK.WEB-DL-PiTBULL", "", true},
		{"michael_katz_krefeld_-_mumien-audiobook-web-dk-2026-cravings_int", "3030", true},
		{"Jo.Nesbo.Hodejegerne.2021.NORWEGIAN.LYDBOK.WEB-DL-GRP", "", true},
		{"Stieg.Larsson.Man.som.hatar.kvinnor.SWEDISH.LJUDBOK.WEBRip-GRP", "", true},
		{"Sebastian.Fitzek.Der.Seelenbrecher.GERMAN.HOERBUCH.WEB-DL-GRP", "", true},
		{"Sebastian Fitzek - Der Seelenbrecher (Hörbuch) WEB-DL", "", true},
		{"Cornelia.Funke.Tintenherz.HÖRSPIEL.WEB-DL-GRP", "", true},
		{"Jussi.Adler-Olsen.Kvinden.i.buret.DANISH.LYDBOG.WEB-DL-GRP", "", true},
		{"Jussi.Adler-Olsen.Kvinden.i.buret.DANISH.AUDIOBOG.WEB-DL-GRP", "", true},
		{"Dutch.Thriller.LUISTERBOEK.WEB-DL-GRP", "", true},
		{"Author - Title (2021) [M4B] WEB-DL", "", true},
		{"Author.Title.2021.UNABRIDGED.MP3.WEB-DL-GRP", "", true},
		{"Author.Title.2021.Narrated.MP3.WEBRip-GRP", "", true},
		{"Author.Title.2021.WEB-DL-GRP", "3030", true},
		{"Author.Title.2021.WEB-DL-GRP", "3010", true},
		{"Author.Title.Audio.Book.WEB-DL-GRP", "", true},
		// Ebook and audiobook titles with no marker stay untouched.
		{"Author - Title (2021) [EPUB]", "7020", true},
		{"Author - Title (Unabridged) MP3", "3030", true},
		// Soft tokens next to an audiobook word.
		{"Michael.Katz.Krefeld.Nattens.Udyr.DANISH.AUDIOBOOK.WEB-DL.AC3-GRP", "", true},
		{"Michael.Katz.Krefeld.Nattens.Udyr.DANISH.AUDIOBOOK.WEB-DL.DD2.0-GRP", "", true},
		{"Sebastian.Fitzek.GERMAN.AUDIOBOOK.WEB-DL.DTS-GRP", "", true},
		{"Author.Title.POLiSH.AUDIOBOOK.WEB-DL.NF-GRP", "", true},
		{"Author.Title.GERMAN.AUDIOBOOK.WEB-DL.AMZN-GRP", "", true},
		{"Sebastian.Fitzek.Der.Seelenbrecher.HOERBUCH.WEB-DL.NF-GRP", "", true},
		{"Author.Title.AUDIOBOOK.WEB-DL.mp4", "", true},
		{"Author.Title.GERMAN.Horbuch.WEB-DL-GRP", "", true},
		{"Author.Title.GERMAN.Hoerbuch.WEB-DL-GRP", "", true},
		{"Forfatter.Titel.Lydboger.WEB-DL-GRP", "", true},
		{"Forfatter.Titel.Lydboeger.WEB-DL-GRP", "", true},
		{"Kirjailija.Nimi.Aanikirja.WEB-DL-GRP", "", true},
		{"Auteur.Titre.Livre.Audio.WEB-DL-GRP", "", true},
		{"Escritor.Titulo.Audiolibro.WEB-DL-GRP", "", true},
		{"Author.Title.UNABRIDGED.WEB-DL-GRP", "", true},
		{"Series.Name.Book.01.AUDIOBOOK.WEB-DL-GRP", "", true},
		{"Series.Name.Book.01.AUDIOBOOK.WEB-DL-GRP", "3030", true},
		{"Author.Title.WEB-DL-GRP", "3030,3030", true},
		// Videos that must still be dropped.
		{"Movie.2020.AUDIOBOOK.WEB-DL.AVC-GRP", "", false},
		{"Movie.2020.AUDIOBOOK.WEB-DL.AV1-GRP", "", false},
		{"Movie.2020.AUDIOBOOK.WEB-DL.VP9-GRP", "", false},
		{"Movie.2020.AUDIOBOOK.WEB-DL.HDR-GRP", "", false},
		{"Movie.2020.AUDIOBOOK.WEB-DL.HDR10-GRP", "", false},
		{"Movie.2020.AUDIOBOOK.WEB-DL.UHD-GRP", "", false},
		{"Movie.2020.AUDIOBOOK.WEB-DL.DV-GRP", "", false},
		{"Movie.2020.AUDIOBOOK.WEB-DL.MULTi-GRP", "", false},
		{"Movie.2020.AUDIOBOOK.WEB-DL.SUBBED-GRP", "", false},
		{"Movie.2020.AUDIOBOOK.WEB-DL.DDP.5.1-GRP", "", false},
		{"Movie.2020.AUDIOBOOK.WEB-DL.AAC.5.1-GRP", "", false},
		{"Audiobook.S01.WEB-DL-GRP", "", false},
		{"Audiobook.Season.1.WEB-DL-GRP", "", false},
		{"Audiobook.1x05.WEB-DL-GRP", "", false},
		{"Movie.2020.AUDIOBOOK.WEB-DL.mkv", "", false},
		{"Movie.2020.WEB-DL.mp4", "", false},
		{"Movie.2021.1080p.WEB-DL.DDP5.1.H.264-GRP", "", false},
		{"The.Audiobook.2019.1080p.WEB-DL.x264-GRP", "", false},
		{"The.Audiobook.2019.WEB-DL.DD5.1-GRP", "", false},
		{"The.Audiobook.2019.WEB-DL-GRP", "2040", false},
		{"Show.S01E02.WEB-DL-GRP", "", false},
		{"Show.S01E02.AUDIOBOOK.WEB-DL-GRP", "3030", false},
		{"Anime.Title.720p.BluRay.x265-GRP", "", false},
		{"Movie.2020.2160p.UHD.BluRay.REMUX-GRP", "", false},
		{"Movie.2020.HDTV.AUDIOBOOK-GRP", "3030", false},
		{"Movie.2020.WEB-DL.AC3-GRP", "3030", false},
		{"Movie.2020.WEB-DL.NF-GRP", "3030", false},
		{"Movie.2020.WEB-DL.DTS-GRP", "", false},
		{"Movie.2020.AUDIOBOOK.WEB-DL.mkv", "3030", false},
		{"Movie.2020.WEB-DL-GRP", "", false},
		{"Movie.2020.WEBRip-GRP", "", false},
		{"Movie.2020.WEB-DL-GRP", "2000", false},
		{"Music.Video.2020.WEB-DL-GRP", "3020", false},
		{"Author.Title.2021.WEB-DL-GRP", "2000,3030", false},
		{"Author.Title.2021.WEB-DL-GRP", "3030,5000", false},
		{"Documentary.2020.WEB-DL.MP3-GRP", "", false},
		{"Series.Name.2020.DVDRip.XviD-GRP", "", false},
	}
	for _, c := range cases {
		r := newznab.SearchResult{GUID: "g", Title: c.title, Category: c.category}
		if c.category != "" {
			r.Categories = strings.Split(c.category, ",")
			r.Category = r.Categories[len(r.Categories)-1]
		}
		kept, dropped := filterNonBookContentDetailed([]newznab.SearchResult{r})
		if c.keep && (len(kept) != 1 || len(dropped) != 0) {
			t.Errorf("%q (cat %q) should be kept, dropped: %+v", c.title, c.category, dropped)
		}
		if !c.keep {
			if len(kept) != 0 || len(dropped) != 1 {
				t.Fatalf("%q (cat %q) should be dropped", c.title, c.category)
			}
			if dropped[0].Stage != StageNonBook || dropped[0].Reason == "" {
				t.Errorf("%q: drop must name the non-book stage and a reason, got %+v", c.title, dropped[0])
			}
		}
	}
}

// TestVideoMarkerGuardReasonText checks the user facing reason distinguishes a
// release dropped for hard video markers from one dropped for a bare WEB-DL.
func TestVideoMarkerGuardReasonText(t *testing.T) {
	_, d := filterNonBookContentDetailed([]newznab.SearchResult{{Title: "Movie.2020.1080p.x264-GRP"}})
	if len(d) != 1 || d[0].Reason != "release name carries video markers (resolution, codec or rip tag)" {
		t.Errorf("unexpected reason for strong marker: %+v", d)
	}
	_, d = filterNonBookContentDetailed([]newznab.SearchResult{{Title: "Movie.2020.WEB-DL-GRP"}})
	if len(d) != 1 || d[0].Reason != "release name carries a WEB-DL or WEBRip tag and nothing marks it as an audiobook" {
		t.Errorf("unexpected reason for bare WEB-DL: %+v", d)
	}
}
