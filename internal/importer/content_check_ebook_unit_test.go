package importer

import "testing"

func TestEbookTitleMatches(t *testing.T) {
	cases := []struct {
		book, file string
		want       bool
	}{
		{"Mary, Mary: Alex Cross, Book 11", "Mary, Mary", true},
		{"Mary, Mary", "Mary, Mary: Alex Cross, Book 11", true},
		{"Mary, Mary: Alex Cross, Book 11", "Mary and Mr Eliot: A Sort of Love Story", false},
		{"The Racketeer", "", true}, // empty metadata is never a mismatch
		{"The Racketeer", "   ", true},
		{"The Racketeer", "Recursion", false},
	}
	for _, c := range cases {
		if got := ebookTitleMatches(c.book, c.file); got != c.want {
			t.Errorf("ebookTitleMatches(%q, %q) = %v, want %v", c.book, c.file, got, c.want)
		}
	}
}

func TestEbookAuthorMatches(t *testing.T) {
	cases := []struct {
		names   []string
		creator string
		want    bool
	}{
		{[]string{"James Patterson"}, "Mary Trevelyan", false},
		{[]string{"James Patterson"}, "James Patterson", true},
		{[]string{"James Patterson"}, "Patterson, James", true},
		{[]string{"James Patterson"}, "James Patterson and Maxine Paetro", true},
		{[]string{"James Patterson"}, "Patterson, James; Paetro, Maxine", true},
		{[]string{"Leslie McFarlane"}, "Franklin W. Dixon", false},
		{[]string{"Leslie McFarlane", "Franklin W. Dixon"}, "Franklin W. Dixon", true},
		{[]string{"J.R.R. Tolkien"}, "Tolkien, J. R. R.", true},
		{[]string{"James Patterson"}, "", true},
		{[]string{"James Patterson"}, "  ", true},
		{nil, "Mary Trevelyan", true}, // no author on record cannot disprove anything
	}
	for _, c := range cases {
		if got := ebookAuthorMatches(c.names, c.creator); got != c.want {
			t.Errorf("ebookAuthorMatches(%q, %q) = %v, want %v", c.names, c.creator, got, c.want)
		}
	}
}

// TestEbookDefiniteMismatch_NegativeCorpus lists real shapes that must import
// silently under block mode. A false positive here refuses a good download, which
// is worse than missing a mismatch, so each row is a case where title or author
// (or both) tells the check the file is plausibly the book.
func TestEbookDefiniteMismatch_NegativeCorpus(t *testing.T) {
	type row struct {
		name              string
		bookTitle         string
		names             []string
		fileTitle, fileBy string
	}
	rows := []row{
		{"subtitle on the book", "The Hobbit, or There and Back Again", []string{"J.R.R. Tolkien"}, "The Hobbit", "J. R. R. Tolkien"},
		{"subtitle on the file", "Sapiens", []string{"Yuval Noah Harari"}, "Sapiens: A Brief History of Humankind", "Yuval Noah Harari"},
		{"diacritics", "Les Misérables", []string{"Victor Hugo"}, "Les Miserables", "Hugo, Victor"},
		{"translated title, same author", "Voyna i mir", []string{"Leo Tolstoy"}, "War and Peace", "Leo Tolstoy"},
		{"transliterated author, same title", "Crime and Punishment", []string{"Fyodor Dostoevsky"}, "Crime and Punishment", "Fyodor Dostoyevsky"},
		{"filing form", "The Lion, the Witch and the Wardrobe", []string{"C. S. Lewis"}, "Lion, the Witch and the Wardrobe, The", "C.S. Lewis"},
		{"ampersand", "Foundation & Empire", []string{"Isaac Asimov"}, "Foundation and Empire", "Isaac Asimov"},
		{"long series prefix", "The Wheel of Time, Book 1: The Eye of the World", []string{"Robert Jordan"}, "The Eye of the World", "Robert Jordan"},
		{"series prefix, author only differs by spelling", "The Stormlight Archive 4: Rhythm of War", []string{"Brandon Sanderson"}, "Rhythm of War", "Sanderson, Brandon"},
		{"compilation title, author matches", "The Complete Sherlock Holmes", []string{"Arthur Conan Doyle"}, "The Adventures of Sherlock Holmes", "Arthur Conan Doyle"},
		{"anthology, editor credited", "Dangerous Women", []string{"George R. R. Martin"}, "Dangerous Women", "George R. R. Martin; Gardner Dozois"},
		{"anthology, creator says Various", "Dangerous Women", []string{"George R. R. Martin"}, "Dangerous Women", "Various"},
		{"another book by the same author", "Mary, Mary: Alex Cross, Book 11", []string{"James Patterson"}, "Cross", "James Patterson"},
		{"title only, no creator", "Mary, Mary", []string{"James Patterson"}, "Cross", ""},
		{"creator only, no title", "Mary, Mary", []string{"James Patterson"}, "", "Somebody Else"},
		{"co-authored, one credit matches", "The President Is Missing", []string{"James Patterson"}, "The President Is Missing", "Bill Clinton, James Patterson"},
		{"pen name through an alias", "The Tower Treasure", []string{"Leslie McFarlane", "Franklin W. Dixon"}, "Hardy Boys 01", "Franklin W. Dixon"},
		{"edition title differs, author same", "Harry Potter and the Philosopher's Stone", []string{"J. K. Rowling"}, "Harry Potter and the Sorcerer's Stone", "J.K. Rowling"},
		{"placeholder creator with a title variant", "Harry Potter and the Philosopher's Stone", []string{"J.K. Rowling"}, "Harry Potter and the Sorcerer's Stone", "Unknown"},
		{"publisher as creator with a title variant", "Harry Potter and the Philosopher's Stone", []string{"J.K. Rowling"}, "Harry Potter and the Sorcerer's Stone", "Scholastic Inc."},
		{"email as creator with a title variant", "Harry Potter and the Philosopher's Stone", []string{"J.K. Rowling"}, "Harry Potter and the Sorcerer's Stone", "scans@example.org"},
		{"hyphen and apostrophe spelling", "The Hitch-Hiker's Guide to the Galaxy", []string{"Douglas Adams"}, "The Hitchhiker's Guide to the Galaxy", "Somebody Else"},
		{"spelled number", "Slaughterhouse-Five", []string{"Kurt Vonnegut"}, "Slaughterhouse 5", "Somebody Else"},
		{"abbreviation", "Dr. Jekyll and Mr. Hyde", []string{"Robert Louis Stevenson"}, "Doctor Jekyll and Mister Hyde", "Somebody Else"},
		{"Russian edition", "Crime and Punishment", []string{"Fyodor Dostoevsky"}, "Преступление и наказание", "Фёдор Достоевский"},
		{"Hebrew edition", "Sapiens", []string{"Yuval Noah Harari"}, "ספיינס", "יובל נח הררי"},
		{"nothing at all", "Mary, Mary", []string{"James Patterson"}, "", ""},
	}
	for _, r := range rows {
		if ebookDefiniteMismatch(r.bookTitle, r.names, r.fileTitle, r.fileBy) {
			t.Errorf("%s: %q by %v vs file %q by %q was flagged, want silent import", r.name, r.bookTitle, r.names, r.fileTitle, r.fileBy)
		}
	}
}

func TestEbookDefiniteMismatch_RealMismatches(t *testing.T) {
	rows := []struct {
		name              string
		bookTitle         string
		names             []string
		fileTitle, fileBy string
	}{
		{"the #3015 report", "Mary, Mary: Alex Cross, Book 11", []string{"James Patterson"}, "Mary and Mr Eliot: A Sort of Love Story", "Mary Trevelyan"},
		{"another book entirely", "The Racketeer", []string{"John Grisham"}, "Recursion", "Blake Crouch"},
		{"house name with no alias on record", "The Tower Treasure", []string{"Leslie McFarlane"}, "Moby Dick", "Franklin W. Dixon"},
	}
	for _, r := range rows {
		if !ebookDefiniteMismatch(r.bookTitle, r.names, r.fileTitle, r.fileBy) {
			t.Errorf("%s: %q by %v vs file %q by %q was not flagged", r.name, r.bookTitle, r.names, r.fileTitle, r.fileBy)
		}
	}
}

func TestEbookSameTitleAuthorOutcome(t *testing.T) {
	rows := []struct {
		name      string
		bookTitle string
		names     []string
		fileTitle string
		creators  []string
		want      sameTitleAuthorOutcome
	}{
		// Definite same-title, different-author mismatches (#4631).
		{"#4631 Fail Safe vs Fail-Safe", "Fail Safe", []string{"Marc Cameron"}, "Fail-Safe", []string{"Eugene Burdick", "Harvey Wheeler"}, sameTitleAuthorDefinite},
		{"#4631 single combined creator", "Fail Safe", []string{"Marc Cameron"}, "Fail-Safe", []string{"Eugene Burdick & Harvey Wheeler"}, sameTitleAuthorDefinite},
		{"same title with series suffix, different real author", "Mary, Mary: Alex Cross, Book 11", []string{"James Patterson"}, "Mary, Mary", []string{"Somebody Else"}, sameTitleAuthorDefinite},
		{"pen name without alias on record", "The Tower Treasure", []string{"Leslie McFarlane"}, "The Tower Treasure", []string{"Franklin W. Dixon"}, sameTitleAuthorDefinite},
		{"placeholder alongside unrelated real creator", "Fail Safe", []string{"Marc Cameron"}, "Fail-Safe", []string{"Unknown", "Eugene Burdick"}, sameTitleAuthorDefinite},
		{"publisher alongside unrelated real creator", "Fail Safe", []string{"Marc Cameron"}, "Fail-Safe", []string{"Standard Ebooks", "Eugene Burdick"}, sameTitleAuthorDefinite},
		{"combined publisher and unrelated real creator", "Fail Safe", []string{"Marc Cameron"}, "Fail-Safe", []string{"Standard Ebooks; Eugene Burdick"}, sameTitleAuthorDefinite},
		{"distinct author with close short surname", "The Book", []string{"Christopher Ross"}, "The Book", []string{"Christopher Rose"}, sameTitleAuthorDefinite},
		{"distinct author with short surname Alice Ross vs Alice Rose", "The Book", []string{"Alice Ross"}, "The Book", []string{"Alice Rose"}, sameTitleAuthorDefinite},
		{"distinct author with middle initial and short surname", "The Book", []string{"John D. Ross"}, "The Book", []string{"John D. Rose"}, sameTitleAuthorDefinite},
		{"distinct author with diverging short surname", "The Book", []string{"Alice Jones"}, "The Book", []string{"Alice James"}, sameTitleAuthorDefinite},
		{"distinct mononyms", "Iliad", []string{"Homer"}, "Iliad", []string{"Virgil"}, sameTitleAuthorDefinite},
		{"non-Latin against non-Latin different author", "Преступление и наказание", []string{"Фёдор Достоевский"}, "Преступление и наказание", []string{"Лев Толстой"}, sameTitleAuthorDefinite},

		// Allowed (silent): matching author, co-authors, aliases, local spellings, patronymics, spacing/apostrophe variants.
		{"co-author listed second in separate dc:creator", "The President Is Missing", []string{"James Patterson"}, "The President Is Missing", []string{"Bill Clinton", "James Patterson"}, sameTitleAuthorAgrees},
		{"pen name matched through alias", "The Tower Treasure", []string{"Leslie McFarlane", "Franklin W. Dixon"}, "The Tower Treasure", []string{"Franklin W. Dixon"}, sameTitleAuthorAgrees},
		{"particle spacing Le Guin vs LeGuin without middle initial", "A Wizard of Earthsea", []string{"Ursula K. Le Guin"}, "A Wizard of Earthsea", []string{"Ursula LeGuin"}, sameTitleAuthorAgrees},
		{"particle spacing Le Guin vs LeGuin with middle initial", "A Wizard of Earthsea", []string{"Ursula K. Le Guin"}, "A Wizard of Earthsea", []string{"Ursula K. LeGuin"}, sameTitleAuthorAgrees},
		{"particle spacing comma form LeGuin, Ursula K.", "A Wizard of Earthsea", []string{"Ursula K. Le Guin"}, "A Wizard of Earthsea", []string{"LeGuin, Ursula K."}, sameTitleAuthorAgrees},
		{"particle spacing comma form Le Guin, Ursula K. vs Ursula LeGuin", "A Wizard of Earthsea", []string{"Le Guin, Ursula K."}, "A Wizard of Earthsea", []string{"Ursula LeGuin"}, sameTitleAuthorAgrees},
		{"particle spacing Don DeLillo vs Don De Lillo", "White Noise", []string{"Don DeLillo"}, "White Noise", []string{"Don De Lillo"}, sameTitleAuthorAgrees},
		{"particle spacing Kate DiCamillo vs Kate Di Camillo", "Because of Winn-Dixie", []string{"Kate DiCamillo"}, "Because of Winn-Dixie", []string{"Kate Di Camillo"}, sameTitleAuthorAgrees},
		{"apostrophe variant Madeleine L'Engle vs Madeleine LEngle", "A Wrinkle in Time", []string{"Madeleine L'Engle"}, "A Wrinkle in Time", []string{"Madeleine LEngle"}, sameTitleAuthorAgrees},
		{"apostrophe variant Flannery O'Connor vs Flannery OConnor", "Wise Blood", []string{"Flannery O'Connor"}, "Wise Blood", []string{"Flannery OConnor"}, sameTitleAuthorAgrees},
		{"apostrophe variant comma form OConnor, Flannery", "Wise Blood", []string{"Flannery O'Connor"}, "Wise Blood", []string{"OConnor, Flannery"}, sameTitleAuthorAgrees},
		{"particle and diacritic John le Carré vs John LeCarre", "Tinker Tailor Soldier Spy", []string{"John le Carré"}, "Tinker Tailor Soldier Spy", []string{"John LeCarre"}, sameTitleAuthorAgrees},
		{"Scottish prefix Anne McCaffrey vs Anne Mc Caffrey", "Dragonflight", []string{"Anne McCaffrey"}, "Dragonflight", []string{"Anne Mc Caffrey"}, sameTitleAuthorAgrees},
		{"Scottish prefix Ian McEwan vs Ian Mc Ewan", "Atonement", []string{"Ian McEwan"}, "Atonement", []string{"Ian Mc Ewan"}, sameTitleAuthorAgrees},
		{"Dutch particle A. E. van Vogt vs A. E. VanVogt", "Slan", []string{"A. E. van Vogt"}, "Slan", []string{"A. E. VanVogt"}, sameTitleAuthorAgrees},
		{"multi-particle Bessel van der Kolk vs Bessel vanderKolk", "The Body Keeps the Score", []string{"Bessel van der Kolk"}, "The Body Keeps the Score", []string{"Bessel vanderKolk"}, sameTitleAuthorAgrees},
		{"partial-join particle Bessel van der Kolk vs Bessel Vander Kolk", "The Body Keeps the Score", []string{"Bessel van der Kolk"}, "The Body Keeps the Score", []string{"Bessel Vander Kolk"}, sameTitleAuthorAgrees},
		{"particle-like given name Ben Franklin stays given name", "Autobiography", []string{"Ben Franklin"}, "Autobiography", []string{"Benj. Franklin"}, sameTitleAuthorAgrees},
		{"transliterated Russian surname spelling", "Crime and Punishment", []string{"Fyodor Dostoevsky"}, "Crime and Punishment", []string{"Fyodor Dostoyevsky"}, sameTitleAuthorAgrees},
		{"German transliteration comma form Dostojewski, Fjodor", "Crime and Punishment", []string{"Fyodor Dostoevsky"}, "Crime and Punishment", []string{"Dostojewski, Fjodor"}, sameTitleAuthorAgrees},
		{"Russian patronymic comma form Dostoyevsky, Fyodor Mikhailovich", "Crime and Punishment", []string{"Fyodor Dostoevsky"}, "Crime and Punishment", []string{"Dostoyevsky, Fyodor Mikhailovich"}, sameTitleAuthorAgrees},
		{"local spelling Lev Tolstoj for Leo Tolstoy", "War and Peace", []string{"Leo Tolstoy"}, "War and Peace", []string{"Lev Tolstoj"}, sameTitleAuthorAgrees},
		{"local spelling Lew Tolstoi for Leo Tolstoy", "War and Peace", []string{"Leo Tolstoy"}, "War and Peace", []string{"Lew Tolstoi"}, sameTitleAuthorAgrees},
		{"initial with transliterated surname", "Crime and Punishment", []string{"Fyodor Dostoevsky"}, "Crime and Punishment", []string{"F. M. Dostojewski"}, sameTitleAuthorAgrees},
		{"transliterated Russian given-name spelling", "The Gulag Archipelago", []string{"Aleksandr Solzhenitsyn"}, "The Gulag Archipelago", []string{"Alexander Solzhenitsyn"}, sameTitleAuthorAgrees},
		{"transliterated given and surname Peter Tschaikowsky", "Swan Lake", []string{"Pyotr Ilyich Tchaikovsky"}, "Swan Lake", []string{"Peter Tschaikowsky"}, sameTitleAuthorAgrees},
		{"long close transliterated surname with matching given", "The Cherry Orchard", []string{"Anton Chekhov"}, "The Cherry Orchard", []string{"Anton Tschechow"}, sameTitleAuthorAgrees},
		{"Russian -off vs -ov transliteration", "Memoirs", []string{"Sergei Rachmaninov"}, "Memoirs", []string{"Sergey Rachmaninoff"}, sameTitleAuthorAgrees},
		{"co-authored transliterated spelling in combined string", "Crime and Punishment", []string{"Fyodor Dostoevsky"}, "Crime and Punishment", []string{"Constance Garnett & Dostojewski, Fjodor"}, sameTitleAuthorAgrees},
		{"German umlaut romanisation accepted via ConfirmedByTitle", "Die Geschichte", []string{"Jörg Müller"}, "Die Geschichte", []string{"Joerg Mueller"}, sameTitleAuthorAgrees},
		{"dropped middle initials accepted via ConfirmedByTitle", "A Game of Thrones", []string{"George R. R. Martin"}, "A Game of Thrones", []string{"George Martin"}, sameTitleAuthorAgrees},
		{"generational suffix after comma", "A Canticle for Leibowitz", []string{"Walter M. Miller"}, "A Canticle for Leibowitz", []string{"Walter M. Miller, Jr."}, sameTitleAuthorAgrees},
		{"identical mononym", "Iliad", []string{"Homer"}, "Iliad", []string{"Homer"}, sameTitleAuthorAgrees},
		{"transliterated mononym", "Golden Verses", []string{"Pythagoras"}, "Golden Verses", []string{"Pithagoras"}, sameTitleAuthorAgrees},
		{"publisher alongside matching author", "Fail Safe", []string{"Marc Cameron"}, "Fail-Safe", []string{"Standard Ebooks", "Marc Cameron"}, sameTitleAuthorAgrees},

		// Uncertain (warn-only, never blocks): unsure local spellings, surname-only similarity, publishers/imprints.
		{"translated first name with matching surname", "Hamlet", []string{"William Shakespeare"}, "Hamlet", []string{"Guillaume Shakespeare"}, sameTitleAuthorUncertain},
		{"translated first name same initial below given threshold", "Around the World", []string{"Jules Verne"}, "Around the World", []string{"Julio Verne"}, sameTitleAuthorUncertain},
		{"shared surname different given name", "Dune", []string{"Frank Herbert"}, "Dune", []string{"Brian Herbert"}, sameTitleAuthorUncertain},
		{"honorific before transliterated name", "War and Peace", []string{"Leo Tolstoy"}, "War and Peace", []string{"Graf Lew Nikolajewitsch Tolstoi"}, sameTitleAuthorUncertain},
		{"looser long transliterated surname", "The Gulag Archipelago", []string{"Aleksandr Solzhenitsyn"}, "The Gulag Archipelago", []string{"Alex Solschenizyn"}, sameTitleAuthorUncertain},
		{"close mononym local spelling", "The Republic", []string{"Plato"}, "The Republic", []string{"Platon"}, sameTitleAuthorUncertain},
		{"un-signposted last-first transliteration swap", "War and Peace", []string{"Leo Tolstoy"}, "War and Peace", []string{"Tolstoj Lev"}, sameTitleAuthorUncertain},
		{"bare transliterated surname without given name", "War and Peace", []string{"Leo Tolstoy"}, "War and Peace", []string{"Tolstoj"}, sameTitleAuthorUncertain},
		{"bare joined compound surname LeGuin", "A Wizard of Earthsea", []string{"Ursula K. Le Guin"}, "A Wizard of Earthsea", []string{"LeGuin"}, sameTitleAuthorUncertain},
		{"bare spaced compound surname Le Guin", "A Wizard of Earthsea", []string{"Ursula LeGuin"}, "A Wizard of Earthsea", []string{"Le Guin"}, sameTitleAuthorUncertain},
		{"compound surname with different given name", "Wise Blood", []string{"Flannery O'Connor"}, "Wise Blood", []string{"Brian OConnor"}, sameTitleAuthorUncertain},
		{"combined creator with uncertain spelling", "Hamlet", []string{"William Shakespeare"}, "Hamlet", []string{"Some Editor; Guillaume Shakespeare"}, sameTitleAuthorUncertain},
		{"imprint Ace Books", "Dune", []string{"Frank Herbert"}, "Dune", []string{"Ace Books"}, sameTitleAuthorUncertain},
		{"imprint Gollancz", "Dune", []string{"Frank Herbert"}, "Dune", []string{"Gollancz"}, sameTitleAuthorUncertain},
		{"imprint Standard Ebooks", "War and Peace", []string{"Leo Tolstoy"}, "War and Peace", []string{"Standard Ebooks"}, sameTitleAuthorUncertain},
		{"corporate publisher Scholastic Inc.", "Fail Safe", []string{"Marc Cameron"}, "Fail-Safe", []string{"Scholastic Inc."}, sameTitleAuthorUncertain},
		{"publisher with and in name", "The Waste Land", []string{"T. S. Eliot"}, "The Waste Land", []string{"Faber and Faber"}, sameTitleAuthorUncertain},
		{"publisher with corporate region suffix", "Dune", []string{"Frank Herbert"}, "Dune", []string{"Penguin Group USA"}, sameTitleAuthorUncertain},
		{"leading Editions publisher", "The Stranger", []string{"Albert Camus"}, "The Stranger", []string{"Editions Gallimard"}, sameTitleAuthorUncertain},
		{"combined publishers", "Dune", []string{"Frank Herbert"}, "Dune", []string{"Ace Books; Gollancz"}, sameTitleAuthorUncertain},
		{"placeholder and publisher", "Dune", []string{"Frank Herbert"}, "Dune", []string{"Unknown; Standard Ebooks"}, sameTitleAuthorUncertain},

		// Allowed (silent): missing, empty, or pure placeholder creators.
		{"no creators", "Fail Safe", []string{"Marc Cameron"}, "Fail-Safe", nil, sameTitleAuthorAgrees},
		{"blank creator", "Fail Safe", []string{"Marc Cameron"}, "Fail-Safe", []string{"   "}, sameTitleAuthorAgrees},
		{"placeholder Unknown", "Fail Safe", []string{"Marc Cameron"}, "Fail-Safe", []string{"Unknown"}, sameTitleAuthorAgrees},
		{"placeholder Various", "Fail Safe", []string{"Marc Cameron"}, "Fail-Safe", []string{"Various"}, sameTitleAuthorAgrees},
		{"combined placeholders", "Fail Safe", []string{"Marc Cameron"}, "Fail-Safe", []string{"Unknown; Various"}, sameTitleAuthorAgrees},
		{"multiple placeholder creators", "Fail Safe", []string{"Marc Cameron"}, "Fail-Safe", []string{"Unknown", "Various"}, sameTitleAuthorAgrees},
		{"email creator", "Fail Safe", []string{"Marc Cameron"}, "Fail-Safe", []string{"scans@example.org"}, sameTitleAuthorAgrees},
		{"punctuation or initials only", "Fail Safe", []string{"Marc Cameron"}, "Fail-Safe", []string{"J. K."}, sameTitleAuthorAgrees},

		// Allowed (silent): missing title, different title, cross-script, or no author on record.
		{"empty file title", "Fail Safe", []string{"Marc Cameron"}, "", []string{"Eugene Burdick"}, sameTitleAuthorAgrees},
		{"empty book title", "", []string{"Marc Cameron"}, "Fail-Safe", []string{"Eugene Burdick"}, sameTitleAuthorAgrees},
		{"different title handled elsewhere", "The Racketeer", []string{"John Grisham"}, "Recursion", []string{"Blake Crouch"}, sameTitleAuthorAgrees},
		{"non-Latin file title against Latin book title", "Crime and Punishment", []string{"Fyodor Dostoevsky"}, "Преступление и наказание", []string{"Лев Толстой"}, sameTitleAuthorAgrees},
		{"non-Latin creator with Latin-only author record", "Crime and Punishment", []string{"Fyodor Dostoevsky"}, "Crime and Punishment", []string{"Фёдор Достоевский"}, sameTitleAuthorAgrees},
		{"mixed scripts fail open when one creator is uncomparable", "Crime and Punishment", []string{"Fyodor Dostoevsky"}, "Crime and Punishment", []string{"Eugene Burdick", "Фёдор Достоевский"}, sameTitleAuthorAgrees},
		{"combined string with uncomparable script fails open", "Crime and Punishment", []string{"Fyodor Dostoevsky"}, "Crime and Punishment", []string{"Some Translator & Фёдор Достоевский"}, sameTitleAuthorAgrees},
		{"mixed scripts match when another creator agrees", "Crime and Punishment", []string{"Fyodor Dostoevsky"}, "Crime and Punishment", []string{"Фёдор Достоевский", "Fyodor Dostoevsky"}, sameTitleAuthorAgrees},
		{"no wanted author names", "Fail Safe", nil, "Fail-Safe", []string{"Eugene Burdick"}, sameTitleAuthorAgrees},
		{"only blank wanted author names", "Fail Safe", []string{"  "}, "Fail-Safe", []string{"Eugene Burdick"}, sameTitleAuthorAgrees},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			if got := ebookSameTitleAuthorOutcome(r.bookTitle, r.names, r.fileTitle, r.creators); got != r.want {
				t.Errorf("ebookSameTitleAuthorOutcome(%q, %v, %q, %v) = %v, want %v",
					r.bookTitle, r.names, r.fileTitle, r.creators, got, r.want)
			}
		})
	}
}

func TestSameTitleAuthorHelpers(t *testing.T) {
	if looksLikePublisherOrImprint("") || looksLikePublisherOrImprint("   ") {
		t.Error("blank string must not look like a publisher")
	}
	if p := authorNameParts("   "); p.given != nil || p.surname != "" || p.compound != "" || p.fullFold != "" {
		t.Errorf("authorNameParts(blank) = %+v, want zero value", p)
	}
	if p := authorNameParts("Walter M. Miller Jr."); len(p.given) != 2 || p.surname != "miller" || p.compound != "miller" {
		t.Errorf("authorNameParts(Jr) = %+v, want given=[walter m] surname=miller", p)
	}
	if p := authorNameParts("Ursula K. Le Guin"); p.surname != "guin" || p.compound != "leguin" || p.fullFold != "ursulakleguin" {
		t.Errorf("authorNameParts(Le Guin) = %+v, want surname=guin compound=leguin", p)
	}
	if got := sameTitlePairOutcome("Jane Smith", "Jane Smyth"); got != sameTitleAuthorAgrees {
		t.Errorf("sameTitlePairOutcome(Smith/Smyth) = %v, want agrees", got)
	}
}

func TestEbookDefiniteMismatchCreators(t *testing.T) {
	cases := []struct {
		name      string
		bookTitle string
		names     []string
		fileTitle string
		creators  []string
		want      bool
	}{
		{
			name:      "co-author listed second rescues mismatched title",
			bookTitle: "Voyna i mir",
			names:     []string{"Leo Tolstoy"},
			fileTitle: "War and Peace",
			creators:  []string{"Constance Garnett", "Leo Tolstoy"},
			want:      false,
		},
		{
			name:      "multiple unrelated real authors on mismatched title",
			bookTitle: "The Racketeer",
			names:     []string{"John Grisham"},
			fileTitle: "Recursion",
			creators:  []string{"Eugene Burdick", "Harvey Wheeler"},
			want:      true,
		},
		{
			name:      "publisher alongside unrelated author on mismatched title",
			bookTitle: "The Racketeer",
			names:     []string{"John Grisham"},
			fileTitle: "Recursion",
			creators:  []string{"Penguin Random House", "Blake Crouch"},
			want:      true,
		},
		{
			name:      "placeholder-only multi-creators never count as definite mismatch",
			bookTitle: "The Racketeer",
			names:     []string{"John Grisham"},
			fileTitle: "Recursion",
			creators:  []string{"Unknown", "Various"},
			want:      false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ebookDefiniteMismatchCreators(c.bookTitle, c.names, c.fileTitle, c.creators); got != c.want {
				t.Errorf("ebookDefiniteMismatchCreators(%q, %v, %q, %v) = %v, want %v",
					c.bookTitle, c.names, c.fileTitle, c.creators, got, c.want)
			}
		})
	}
}

func TestMetaCreatorsAndDisplayHelpers(t *testing.T) {
	if got := metaCreators(EpubMetadata{Author: "A", Authors: []string{"A", "B"}}); len(got) != 2 || got[1] != "B" {
		t.Errorf("metaCreators(Authors) = %v, want [A B]", got)
	}
	if got := metaCreators(EpubMetadata{Author: "Solo"}); len(got) != 1 || got[0] != "Solo" {
		t.Errorf("metaCreators(Author fallback) = %v, want [Solo]", got)
	}
	if got := metaCreators(EpubMetadata{}); len(got) != 0 {
		t.Errorf("metaCreators(empty) = %v, want nil", got)
	}
	if got := metaDisplayAuthor(EpubMetadata{Author: "A", Authors: []string{"A", "B"}}); got != "A, B" {
		t.Errorf("metaDisplayAuthor(multi) = %q, want %q", got, "A, B")
	}
	if got := metaDisplayAuthor(EpubMetadata{Author: "Solo", Authors: []string{"Solo"}}); got != "Solo" {
		t.Errorf("metaDisplayAuthor(single) = %q, want %q", got, "Solo")
	}
}
