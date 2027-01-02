package indexer

import (
	"testing"

	"github.com/vavallee/bindery/internal/indexer/newznab"
)

func keptUnder(title string, allowed ...string) bool {
	kept, _ := SplitByAllowedLanguages([]newznab.SearchResult{{GUID: "g", Title: title}}, allowed)
	return len(kept) == 1
}

// Release names written in another language that carry no language tag, from
// #4273 (DrunkenSlug sends no language attribute). The lowercase German article
// in "Kinder des Nebels" is evidence enough; the release used to pass an
// English only profile and was auto grabbed.
func TestSplitByAllowedLanguages_UntaggedForeignTitles(t *testing.T) {
	foreign := []string{
		"Brandon Sanderson - Kinder des Nebels (Mistborn 1) (2012) MP3",
		"Brandon Sanderson - Mistborn 3 - Herrscher des Lichts (2012) MP3",
		"Brandon Sanderson - Mistborn 4 - Jäger der Macht (2012) MP3",
		"Brandon Sanderson - Bänder der Trauer (Mistborn 6) (2017) MP3",
		"Brandon_Sanderson-Kinder_des_Nebels-2012-MP3",
		"Cornelia Funke - Tintenherz Teil 2 (2005) MP3",
		"Writer - Die Chroniken 2. Teil (epub)",
		"Writer - Die drei Fragezeichen Folge 101 MP3",
		"Writer - Stolz und Vorurteil (epub)",
		"Victor Hugo - les Misérables (epub)",
		"Writer - une saison en enfer (epub)",
		"Writer - el amor en los tiempos del cólera (epub)",
		"Writer - la storia della colonna infame (epub)",
	}
	for _, title := range foreign {
		if keptUnder(title, "eng") {
			t.Errorf("%q kept under eng, want dropped", title)
		}
	}

	// The same release is wanted when its language is allowed, and the
	// filter is off for "any" and for no setting at all.
	for _, tc := range []struct {
		title   string
		allowed []string
	}{
		{"Brandon Sanderson - Kinder des Nebels (Mistborn 1) (2012) MP3", []string{"eng", "ger"}},
		{"Brandon Sanderson - Kinder des Nebels (Mistborn 1) (2012) MP3", []string{"any"}},
		{"Brandon Sanderson - Kinder des Nebels (Mistborn 1) (2012) MP3", nil},
		{"Victor Hugo - les Misérables (epub)", []string{"fre"}},
		{"Writer - el amor en los tiempos del cólera (epub)", []string{"spa"}},
		{"Writer - la storia della colonna infame (epub)", []string{"ita"}},
		// "des" is French as well as German, so a French allowing profile
		// does not drop it on that word alone.
		{"Writer - Kinder des Nebels (epub)", []string{"eng", "fre"}},
	} {
		if !keptUnder(tc.title, tc.allowed...) {
			t.Errorf("%q dropped under %v, want kept", tc.title, tc.allowed)
		}
	}
}

// English release names that must never be dropped on the function word
// evidence: name particles, capitalised names, English words that look like a
// marker, weak words alone, and accented author names.
func TestSplitByAllowedLanguages_FunctionWordsKeepEnglish(t *testing.T) {
	english := []string{
		"Bessel van der Kolk - The Body Keeps the Score (2014) [EPUB]",
		"Bessel van der Kolk M.D. - The Body Keeps the Score MP3",
		"Laurens van der Post - Venture to the Interior (epub)",
		"Ursula von der Leyen - Biography (epub)",
		"Des Hunt - Steel Pelicans (epub)",
		"Des Ryan - The Long Way Home (epub)",
		"Ian Fleming - Live and Let Die (1954) MP3",
		"Ian Fleming - Live And Let Die (Unabridged) MP3",
		"Roderick Thorp - Nothing Lasts Forever (Die Hard) (epub)",
		"Karl Marx - Das Kapital (Penguin Classics) (epub)",
		"Daphne du Maurier - Rebecca (1938) [EPUB]",
		"Guy de Maupassant - Selected Short Stories (epub)",
		"Alexis de Tocqueville - Democracy in America [EN] (epub)",
		"John le Carre - The Spy Who Came in from the Cold (epub)",
		"Ursula K. Le Guin - The Left Hand of Darkness (epub)",
		"Guillermo del Toro - Pan's Labyrinth (epub)",
		"Victor Hugo - Les Miserables (Penguin Classics) (epub)",
		"Raymond Chandler - The Long Goodbye (Los Angeles) (epub)",
		"Hunter S. Thompson - Fear and Loathing in Las Vegas (epub)",
		"Erich Maria Remarque - All Quiet on the Western Front (epub)",
		"Patrick Süskind - Perfume (epub)",
		"Günter Grass - The Tin Drum (epub)",
		"Motley Crue - The Dirt (Mötley Crüe) MP3",
		"Cece Bell - El Deafo (epub)",
		"Brandon Sanderson - Mistborn - The Final Empire (2006) MP3",
		"Michael Ende - The Neverending Story (Band 1) MP3",
		"Della Owens - Where the Crawdads Sing (epub)",
		"Dan Brown - Angels and Demons (Libro.fm) MP3",
		"Richard Bandler - Frogs into Princes (epub)",
		"BRANDON SANDERSON - DER MISTBORN COLLECTION MP3",
		"Ein Bericht - Writer (epub)",
		"Writer - The Hobbit (Unabridged) [Libro.fm] MP3",
	}
	for _, title := range english {
		if !keptUnder(title, "eng") {
			t.Errorf("%q dropped under eng, want kept", title)
		}
	}
}

// An allowed language named in the release name wins over the function
// words, as it does over the indexer's language attribute.
func TestSplitByAllowedLanguages_FunctionWordsYieldToAllowedTag(t *testing.T) {
	for _, title := range []string{
		"Writer - Kinder des Nebels [ENG] (epub)",
		// A glued tag only the release name detectors read.
		"Writer - Kinder des Nebels EnglishAudiobook MP3",
	} {
		if !keptUnder(title, "eng") {
			t.Errorf("%q, tagged English, was dropped on a German article", title)
		}
	}
}

// Review of #4706: names that the first version dropped from an English
// profile. All lower case scene names carry no case signal; an English word
// such as "the" beside the article marks an English name; Teil and Folge are
// surnames or words unless a number goes with them.
func TestSplitByAllowedLanguages_FunctionWordsKeepEnglishReview(t *testing.T) {
	for _, title := range []string{
		"los.alamos.noir.2019.epub",
		"los_alamos_noir_2019_epub",
		"los alamos - the secret city (epub)",
		"les miserables victor hugo epub",
		"stolz und vorurteil epub",
		"Mad Max und the Wasteland epub",
		"Charles Folge - Tales (epub)",
		"Steven Teil - Poems (epub)",
		"John Doe - Folge Me (epub)",
		"Writer - Teil of the Dragon (epub)",
	} {
		if !keptUnder(title, "eng") {
			t.Errorf("%q dropped under eng, want kept", title)
		}
	}
}

// The wanted book's own title and author never count as evidence: wanting an
// English book whose title keeps a foreign article must not drop its release.
func TestSplitByAllowedLanguagesFor_OwnTitleAndAuthorExempt(t *testing.T) {
	cases := []struct{ title, book, author string }{
		{"Paul Smith - Los Alamos Noir (2019) [EPUB]", "Los Alamos Noir", "Paul Smith"},
		{"Writer - Kinder Of The Moon - las Cruces (epub)", "Kinder of the Moon: las Cruces", "Writer"},
		{"Anna Folge - Deep Water Teil 2 (epub)", "Deep Water Teil 2", "Anna Folge"},
		{"Hans der Grosse - The Long Road (epub)", "The Long Road", "Hans der Grosse"},
	}
	for _, c := range cases {
		res := []newznab.SearchResult{{GUID: "g", Title: c.title}}
		if kept, _ := SplitByAllowedLanguagesFor(res, []string{"eng"}, c.book, c.author); len(kept) != 1 {
			t.Errorf("%q dropped while wanting %q by %q", c.title, c.book, c.author)
		}
	}
	// The exemption is for a release that carries the wanted title or author,
	// not for every release sharing one word with them.
	for _, c := range []struct{ title, book, author string }{
		{"Brandon Sanderson - Kinder des Nebels (Mistborn 1) MP3", "The Count of Des Moines", "Jane Smith"},
		{"Brandon Sanderson - Kinder des Nebels (Mistborn 1) MP3", "The Long Road", "Charles des Granges"},
		{"Writer - Noir in los Angeles (epub)", "Los Alamos Noir", "Paul Smith"},
	} {
		res := []newznab.SearchResult{{GUID: "g", Title: c.title}}
		if kept, _ := SplitByAllowedLanguagesFor(res, []string{"eng"}, c.book, c.author); len(kept) != 0 {
			t.Errorf("%q kept while wanting %q by %q: a shared word is not the wanted title", c.title, c.book, c.author)
		}
	}
	// Exempting the wanted words does not exempt others.
	res := []newznab.SearchResult{{GUID: "g", Title: "Brandon Sanderson - Kinder des Nebels (Mistborn 1) MP3"}}
	if kept, _ := SplitByAllowedLanguagesFor(res, []string{"eng"}, "Mistborn: The Final Empire", "Brandon Sanderson"); len(kept) != 0 {
		t.Error("a German release of another book was kept")
	}
}
