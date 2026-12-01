package indexer

import "testing"

// colonSiblingCase is one main title only release judged against the wanted
// "Main: Subtitle" book and what the library knows about it (#4230).
type colonSiblingCase struct {
	name     string
	title    string
	author   string
	release  string
	bc       bookContext
	wantKept bool
}

// colonSiblingCases pins #4230. The issue's releases name another of the
// author's library books, a decimal series number or a later number next to
// the main title, and are rejected. The review's releases are the wanted book
// itself, with the library holding the same series written another way
// ("Mistborn 1", "Star Wars: X-Wing"), and are kept.
var colonSiblingCases = []colonSiblingCase{
	// The issue's four releases.
	{"issue: series prefix then sibling after", "Fate of the Jedi: Abyss", "Troy Denning",
		"Star Wars - Fate of the Jedi - Vortex by Troy Denning",
		bookContext{seriesTitle: "Fate of the Jedi", otherTitles: []string{"Fate of the Jedi: Vortex", "Fate of the Jedi: Backlash"}}, false},
	{"issue: sibling stored with franchise prefix", "Fate of the Jedi: Abyss", "Troy Denning",
		"Star Wars - Fate of the Jedi - Vortex by Troy Denning",
		bookContext{otherTitles: []string{"Star Wars: Fate of the Jedi: Vortex"}}, false},
	{"issue: sibling before series name", "X-Wing: Iron Fist", "Aaron Allston",
		"Mercy Kill Star Wars X-Wing by Aaron Allston",
		bookContext{otherTitles: []string{"Mercy Kill", "Starfighters of Adumar"}}, false},
	{"issue: sibling stored with series prefix, named before it", "X-Wing: Iron Fist", "Aaron Allston",
		"Mercy Kill Star Wars X-Wing by Aaron Allston",
		bookContext{otherTitles: []string{"X-Wing: Mercy Kill"}}, false},
	{"issue: decimal position with sibling in library", "A Thousand Li: Book 4 of A Thousand Li", "Tao Wong",
		"Tao Wong - [A Thousand Li 03.5] - The Favored Son (azw3)",
		bookContext{seriesTitle: "A Thousand Li", seriesPosition: "4", otherTitles: []string{"The Favored Son"}}, false},
	{"issue: decimal position alone", "A Thousand Li: Book 4 of A Thousand Li", "Tao Wong",
		"Tao Wong - [A Thousand Li 03.5] - The Favored Son (azw3)",
		bookContext{seriesTitle: "A Thousand Li", seriesPosition: "4"}, false},
	{"issue: bracketed number, position known", "Wayward Pines: osa I", "Blake Crouch",
		"Blake Crouch - [Wayward Pines 02] - Wayward (retail) (azw3)",
		bookContext{seriesTitle: "Wayward Pines", seriesPosition: "1", otherTitles: []string{"Wayward"}}, false},
	{"issue: bracketed number, nothing known", "Wayward Pines: osa I", "Blake Crouch",
		"Blake Crouch - [Wayward Pines 02] - Wayward (retail) (azw3)",
		bookContext{}, false},

	// The review's releases: the library holds the wanted book's series in
	// another spelling, which is not another book.
	{"review: Mistborn 1 in library, series known", "Mistborn: The Final Empire", "Brandon Sanderson",
		"Brandon Sanderson - Mistborn 1 (epub)",
		bookContext{seriesTitle: "Mistborn", seriesPosition: "1", otherTitles: []string{"Mistborn 1"}}, true},
	{"review: Mistborn 1 in library, nothing else known", "Mistborn: The Final Empire", "Brandon Sanderson",
		"Brandon Sanderson - Mistborn 1 (epub)",
		bookContext{otherTitles: []string{"Mistborn 1"}}, true},
	{"review: Overlord Vol. 1 in library", "Overlord: The Undead King", "Kugane Maruyama",
		"Kugane Maruyama - Overlord Vol. 1 (epub)",
		bookContext{otherTitles: []string{"Overlord, Vol. 1"}}, true},
	{"review: Cradle 8 in library", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - Cradle 8 (epub)",
		bookContext{seriesTitle: "Cradle", seriesPosition: "8", otherTitles: []string{"Cradle 8"}}, true},
	{"review: franchise prefixed series in library", "Fate of the Jedi: Abyss", "Troy Denning",
		"Troy Denning - Star Wars Fate of the Jedi 03 (epub)",
		bookContext{seriesTitle: "Fate of the Jedi", seriesPosition: "3", otherTitles: []string{"Star Wars: Fate of the Jedi"}}, true},
	{"review: franchise prefixed main title in library", "X-Wing: Iron Fist", "Aaron Allston",
		"Star Wars X-Wing 6 by Aaron Allston",
		bookContext{otherTitles: []string{"Star Wars: X-Wing"}}, true},
	{"review: calibre .0 index equal to position", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - [Cradle 08.0] (epub)",
		bookContext{seriesTitle: "Cradle", seriesPosition: "8"}, true},
	{"review: calibre .0 index at the top of a range", "Cradle: Foundation", "Will Wight",
		"Will Wight - [Cradle 03.0] (epub)",
		bookContext{seriesTitle: "Cradle", seriesPosition: "1-3"}, true},
	{"review: date after the main title", "Wayward Pines: osa I", "Blake Crouch",
		"Blake Crouch - Wayward Pines 12.05.2014 (epub)",
		bookContext{seriesTitle: "Wayward Pines", seriesPosition: "1"}, true},
	{"review: date with a one digit month after the main title", "Wayward Pines: Welcome Home", "Blake Crouch",
		"Blake Crouch - Wayward Pines 12.5.2014 (epub)",
		bookContext{seriesTitle: "Wayward Pines", seriesPosition: "1"}, true},
	{"review: date after the main title, plain subtitle", "Wayward Pines: Welcome Home", "Blake Crouch",
		"Blake Crouch - Wayward Pines 12.05.2014 (epub)",
		bookContext{seriesTitle: "Wayward Pines", seriesPosition: "1"}, true},

	// The decimal rule on its own.
	{"decimal: another book's novella", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - [Cradle 07.5] (epub)",
		bookContext{seriesTitle: "Cradle", seriesPosition: "8"}, false},
	{"decimal: behind a marker word", "A Thousand Li: Book 4 of A Thousand Li", "Tao Wong",
		"Tao Wong - A Thousand Li Book 3.5 (epub)",
		bookContext{seriesTitle: "A Thousand Li", seriesPosition: "4"}, false},
	{"decimal: inside the position range", "A Thousand Li: The Second Realm", "Tao Wong",
		"Tao Wong - [A Thousand Li 03.5] (epub)",
		bookContext{seriesTitle: "A Thousand Li", seriesPosition: "3-4"}, true},
	{"decimal: .0 index of another book", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - [Cradle 07.0] (epub)",
		bookContext{seriesTitle: "Cradle", seriesPosition: "8"}, false},
	{"decimal: a size is not a position", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - Cradle 1.5 GB (mp3)",
		bookContext{seriesTitle: "Cradle", seriesPosition: "8"}, true},
	{"decimal: no position known", "A Thousand Li: Book 4 of A Thousand Li", "Tao Wong",
		"Tao Wong - [A Thousand Li 03.5] (azw3)",
		bookContext{}, true},
	{"short word ending the main title: whole number of another book", "A Thousand Li: Book 4 of A Thousand Li", "Tao Wong",
		"Tao Wong - [A Thousand Li 03] (azw3)",
		bookContext{seriesTitle: "A Thousand Li", seriesPosition: "4"}, false},
	{"short word ending the main title: own number", "A Thousand Li: Book 4 of A Thousand Li", "Tao Wong",
		"Tao Wong - [A Thousand Li 04] (azw3)",
		bookContext{seriesTitle: "A Thousand Li", seriesPosition: "4"}, true},

	// Numbering subtitles.
	{"numbering subtitle: own number", "Wayward Pines: osa I", "Blake Crouch",
		"Blake Crouch - [Wayward Pines 01] - Pines (azw3)",
		bookContext{seriesTitle: "Wayward Pines", seriesPosition: "1", otherTitles: []string{"Wayward"}}, true},
	{"numbering subtitle: plain main title", "Wayward Pines: osa I", "Blake Crouch",
		"Blake Crouch - Wayward Pines (epub)",
		bookContext{}, true},
	{"numbering subtitle: part count is not a volume", "Dune: Part One", "Frank Herbert",
		"Frank Herbert - Dune 2 of 3 (mp3)",
		bookContext{}, true},

	// Omnibus and box sets.
	{"set titles in library are not siblings", "Mistborn: The Final Empire", "Brandon Sanderson",
		"Brandon Sanderson - Mistborn (epub)",
		bookContext{otherTitles: []string{"Mistborn Trilogy", "The Mistborn Saga Boxed Set", "Mistborn: The Original Trilogy"}}, true},
	{"box set release with set titles in library", "A Thousand Li: Book 4 of A Thousand Li", "Tao Wong",
		"Tao Wong - A Thousand Li Books 1-3 (epub)",
		bookContext{seriesTitle: "A Thousand Li", seriesPosition: "4", otherTitles: []string{"The Favored Son", "A Thousand Li Omnibus"}}, true},

	// Articles.
	{"article: sibling with articles", "The Dark Tower: The Gunslinger", "Stephen King",
		"Stephen King - The Dark Tower - The Drawing of the Three (epub)",
		bookContext{otherTitles: []string{"The Dark Tower: The Drawing of the Three", "The Dark Tower"}}, false},
	{"article: library drops the article the release keeps", "The Dark Tower: The Gunslinger", "Stephen King",
		"Stephen King - The Dark Tower - The Drawing of the Three (epub)",
		bookContext{otherTitles: []string{"Drawing of the Three"}}, false},
	{"article: plain main title without its article", "The Dark Tower: The Gunslinger", "Stephen King",
		"Stephen King - Dark Tower (epub)",
		bookContext{otherTitles: []string{"The Dark Tower: The Drawing of the Three"}}, true},

	// Punctuation and diacritics.
	{"diacritics: sibling without the accent", "Les Misérables: Fantine", "Victor Hugo",
		"Victor Hugo - Les Miserables - Cosette (epub)",
		bookContext{otherTitles: []string{"Les Misérables: Cosette"}}, false},
	{"diacritics: plain main title", "Les Misérables: Fantine", "Victor Hugo",
		"Victor Hugo - Les Misérables (epub)",
		bookContext{otherTitles: []string{"Les Misérables: Cosette"}}, true},
	{"punctuation: apostrophe dropped in a dotted name", "The Expanse: Leviathan Wakes", "James S. A. Corey",
		"The.Expanse.Calibans.War.EPUB",
		bookContext{otherTitles: []string{"The Expanse: Caliban's War"}}, false},
	{"punctuation: edition library title", "Mistborn: The Final Empire", "Brandon Sanderson",
		"Brandon Sanderson - Mistborn Tenth Anniversary Edition (epub)",
		bookContext{otherTitles: []string{"Mistborn: Tenth Anniversary Edition"}}, true},
	{"punctuation: roman numeral library title", "Mistborn: The Final Empire", "Brandon Sanderson",
		"Brandon Sanderson - Mistborn (epub)",
		bookContext{otherTitles: []string{"Mistborn III", "Mistborn Book Two"}}, true},

	// A library title equal to the series name.
	{"series name in library: franchise prefixed series", "Fate of the Jedi: Abyss", "Troy Denning",
		"Troy Denning - Star Wars - Fate of the Jedi (epub)",
		bookContext{seriesTitle: "Star Wars: Fate of the Jedi", otherTitles: []string{"Star Wars: Fate of the Jedi"}}, true},
	{"series name in library: series without the main title", "X-Wing: Iron Fist", "Aaron Allston",
		"Star Wars Legends - X-Wing 6 by Aaron Allston",
		bookContext{seriesTitle: "Star Wars Legends", otherTitles: []string{"Star Wars Legends"}}, true},
	{"series name in library: equal to the main title", "Wayward Pines: osa I", "Blake Crouch",
		"Blake Crouch - Wayward Pines (epub)",
		bookContext{seriesTitle: "Wayward Pines", otherTitles: []string{"Wayward Pines", "The Wayward Pines Trilogy"}}, true},

	// A sibling's title used as the series label of the wanted book.
	{"series label: sibling title in brackets with a number", "X-Wing: Iron Fist", "Aaron Allston",
		"Aaron Allston - Star Wars X-Wing (Rogue Squadron 6) (epub)",
		bookContext{otherTitles: []string{"X-Wing: Rogue Squadron"}}, true},
	{"series label: sibling title followed by a number", "X-Wing: Iron Fist", "Aaron Allston",
		"Aaron Allston - Star Wars X-Wing Rogue Squadron 6 (epub)",
		bookContext{otherTitles: []string{"Star Wars: X-Wing: Rogue Squadron"}}, true},
	{"series label: sibling title followed by a year is not a label", "X-Wing: Iron Fist", "Aaron Allston",
		"Aaron Allston - X-Wing - Mercy Kill 2012 (epub)",
		bookContext{otherTitles: []string{"Mercy Kill"}}, false},

	// The series in brackets and the sibling's name outside them, the commonest
	// release shape.
	{"bracket: series number in brackets, sibling after", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - [Cradle 05] - Ghostwater (epub)",
		bookContext{otherTitles: []string{"Cradle: Ghostwater"}}, false},
	{"bracket: series in brackets, sibling after", "Fate of the Jedi: Abyss", "Troy Denning",
		"Troy Denning - [Fate of the Jedi] - Vortex (epub)",
		bookContext{otherTitles: []string{"Fate of the Jedi: Vortex"}}, false},
	{"bracket: series and number in brackets, sibling after", "Fate of the Jedi: Abyss", "Troy Denning",
		"[Fate of the Jedi 06] - Vortex",
		bookContext{otherTitles: []string{"Fate of the Jedi: Vortex"}}, false},
	{"bracket: sibling's own words inside the bracket are a label", "X-Wing: Iron Fist", "Aaron Allston",
		"Aaron Allston - Star Wars (X-Wing Rogue Squadron) (epub)",
		bookContext{otherTitles: []string{"X-Wing: Rogue Squadron"}}, true},
	{"bracket: own release with the series in brackets", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - [Cradle 08] (epub)",
		bookContext{seriesTitle: "Cradle", seriesPosition: "8", otherTitles: []string{"Cradle: Ghostwater"}}, true},

	// Library titles that carry a series number.
	{"numbered library title: number before the sibling's name", "Fate of the Jedi: Abyss", "Troy Denning",
		"Star Wars - Fate of the Jedi - Vortex by Troy Denning",
		bookContext{otherTitles: []string{"Fate of the Jedi 6: Vortex"}}, false},
	{"numbered library title: volume word and number", "Fate of the Jedi: Abyss", "Troy Denning",
		"Troy Denning - [Fate of the Jedi 06] - Vortex (epub)",
		bookContext{otherTitles: []string{"Fate of the Jedi, Book 6: Vortex"}}, false},
	{"numbered library title: the wanted book itself", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - Cradle 8 (epub)",
		bookContext{otherTitles: []string{"Cradle 8: Wintersteel", "Cradle Book 8"}}, true},

	// A wanted omnibus: its releases list the books it holds, which are the
	// author's other library books and not siblings.
	{"omnibus: trilogy title, range position, contents listed", "Mistborn: The Original Trilogy", "Brandon Sanderson",
		"Brandon Sanderson - [Mistborn 01-03] - The Final Empire, The Well of Ascension, The Hero of Ages (epub)",
		bookContext{seriesTitle: "Mistborn", seriesPosition: "1-3", otherTitles: []string{"Mistborn: The Final Empire", "Mistborn: The Well of Ascension", "Mistborn: The Hero of Ages"}}, true},
	{"omnibus: Books 1-3 title, no position", "The Expanse: Books 1-3", "James S. A. Corey",
		"James S. A. Corey - The Expanse 1-3 - Leviathan Wakes, Caliban's War, Abaddon's Gate (epub)",
		bookContext{otherTitles: []string{"Leviathan Wakes", "Caliban's War", "Abaddon's Gate"}}, true},
	{"omnibus: complete trilogy title", "Wayward Pines: The Complete Trilogy", "Blake Crouch",
		"Blake Crouch - Wayward Pines - Pines, Wayward, The Last Town (epub)",
		bookContext{otherTitles: []string{"Pines", "Wayward", "The Last Town", "Wayward Pines: The Last Town"}}, true},
	{"omnibus: omnibus title", "Overlord: Omnibus 1", "Kugane Maruyama",
		"Kugane Maruyama - Overlord - The Undead King, The Dark Warrior, The Two Leaders (epub)",
		bookContext{otherTitles: []string{"Overlord: The Undead King", "Overlord: The Dark Warrior", "Overlord: The Two Leaders"}}, true},
	{"omnibus: plain title, range position", "Cradle: Volume One", "Will Wight",
		"Will Wight - [Cradle 01-03] - Unsouled, Soulsmith, Blackflame (epub)",
		bookContext{seriesTitle: "Cradle", seriesPosition: "1-3", otherTitles: []string{"Cradle: Unsouled", "Cradle: Soulsmith", "Cradle: Blackflame"}}, true},
	{"omnibus: range position, one book it holds named", "Cradle: Volume One", "Will Wight",
		"Will Wight - Cradle - Soulsmith (epub)",
		bookContext{seriesTitle: "Cradle", seriesPosition: "1-3", otherTitles: []string{"Cradle: Unsouled", "Cradle: Soulsmith", "Cradle: Blackflame"}}, true},
	{"omnibus: plain title, no position, pack release naming one book", "Cradle: Volume One", "Will Wight",
		"Will Wight - Cradle 1-3 - Unsouled (epub)",
		bookContext{otherTitles: []string{"Cradle: Unsouled", "Cradle: Soulsmith", "Cradle: Blackflame"}}, true},
	{"single book: a Book N subtitle is not a set", "A Thousand Li: Book 4 of A Thousand Li", "Tao Wong",
		"Tao Wong - A Thousand Li - The Favored Son (azw3)",
		bookContext{otherTitles: []string{"The Favored Son"}}, false},
	{"omnibus: plain title, no position, contents listed", "Cradle: Volume One", "Will Wight",
		"Will Wight - Cradle - Unsouled, Soulsmith, Blackflame (epub)",
		bookContext{otherTitles: []string{"Cradle: Unsouled", "Cradle: Soulsmith", "Cradle: Blackflame"}}, true},
	{"omnibus: plain title, no position, one book released alone", "Cradle: Volume One", "Will Wight",
		"Will Wight - [Cradle 02] - Soulsmith (epub)",
		bookContext{otherTitles: []string{"Cradle: Unsouled", "Cradle: Soulsmith", "Cradle: Blackflame"}}, false},
	{"omnibus: single book wanted, omnibus release left to the pack rules", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - Cradle - Unsouled, Soulsmith, Blackflame (epub)",
		bookContext{otherTitles: []string{"Cradle: Unsouled", "Cradle: Soulsmith", "Cradle: Blackflame"}}, true},
	{"omnibus: Book 1-3 library title stays a set", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - Cradle - Unsouled, Soulsmith, Blackflame (epub)",
		bookContext{otherTitles: []string{"Cradle Book 1-3: Unsouled, Soulsmith, Blackflame"}}, true},

	{"omnibus: First Cycle title, no position, comma list", "Cradle: The First Cycle", "Will Wight",
		"Will Wight - Cradle - Unsouled, Soulsmith, Blackflame (epub)",
		bookContext{otherTitles: []string{"Cradle: Unsouled", "Cradle: Soulsmith", "Cradle: Blackflame"}}, true},
	{"omnibus: First Cycle title, no position, range and list", "Cradle: The First Cycle", "Will Wight",
		"Will Wight - [Cradle 01-03] - Unsouled, Soulsmith, Blackflame (epub)",
		bookContext{otherTitles: []string{"Cradle: Unsouled", "Cradle: Soulsmith", "Cradle: Blackflame"}}, true},
	{"omnibus: First Cycle title, no position, ampersand list", "Cradle: The First Cycle", "Will Wight",
		"Will Wight - Cradle - Unsouled & Soulsmith & Blackflame (epub)",
		bookContext{otherTitles: []string{"Cradle: Unsouled", "Cradle: Soulsmith", "Cradle: Blackflame"}}, true},
	{"omnibus: plain title, no position, and list", "Cradle: Volume One", "Will Wight",
		"Will Wight - Cradle - Unsouled, Soulsmith and Blackflame (epub)",
		bookContext{otherTitles: []string{"Cradle: Unsouled", "Cradle: Soulsmith", "Cradle: Blackflame"}}, true},

	// A single wanted book: a second library book does not excuse a sibling
	// unless the release really is several books.
	{"single book: second library book only as a label", "X-Wing: Iron Fist", "Aaron Allston",
		"Aaron Allston - X-Wing - Mercy Kill (Wraith Squadron) (epub)",
		bookContext{otherTitles: []string{"X-Wing: Mercy Kill", "X-Wing: Wraith Squadron"}}, false},
	{"single book: second library book listed only inside a bracket", "X-Wing: Iron Fist", "Aaron Allston",
		"Aaron Allston - X-Wing - Mercy Kill, Star Wars Legends (Wraith Squadron, Book 10) (epub)",
		bookContext{otherTitles: []string{"X-Wing: Mercy Kill", "X-Wing: Wraith Squadron"}}, false},
	{"single book: list of two others at a known position", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - Cradle - Unsouled, Soulsmith (epub)",
		bookContext{seriesTitle: "Cradle", seriesPosition: "8", otherTitles: []string{"Cradle: Unsouled", "Cradle: Soulsmith", "Cradle: Blackflame"}}, false},
	{"single book: list of two others at a known position, no series", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - Cradle - Unsouled, Soulsmith (epub)",
		bookContext{seriesPosition: "8", otherTitles: []string{"Cradle: Unsouled", "Cradle: Soulsmith", "Cradle: Blackflame"}}, false},
	{"single book: range list that leaves the position out", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - [Cradle 01-03] - Unsouled, Soulsmith, Blackflame (epub)",
		bookContext{seriesTitle: "Cradle", seriesPosition: "8", otherTitles: []string{"Cradle: Unsouled", "Cradle: Soulsmith", "Cradle: Blackflame"}}, false},
	{"single book: range list that leaves the position out, no series", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - [Cradle 01-03] - Unsouled, Soulsmith, Blackflame (epub)",
		bookContext{seriesPosition: "8", otherTitles: []string{"Cradle: Unsouled", "Cradle: Soulsmith", "Cradle: Blackflame"}}, false},
	{"single book: a word of another title elsewhere does not excuse", "Fate of the Jedi: Abyss", "Troy Denning",
		"Star Wars - Fate of the Jedi - Vortex by Troy Denning Allies Audio",
		bookContext{otherTitles: []string{"Fate of the Jedi: Vortex", "Fate of the Jedi: Allies"}}, false},

	// The range after the main title, read against a known position.
	{"range: leaves the position out, no library", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - [Cradle 01-03] (epub)",
		bookContext{seriesTitle: "Cradle", seriesPosition: "8"}, false},
	{"range: holds the position, left to the pack rules", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - [Cradle 07-09] (epub)",
		bookContext{seriesTitle: "Cradle", seriesPosition: "8"}, true},
	{"range: a part range is a split recording", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - Cradle Part 1-2 (mp3)",
		bookContext{seriesTitle: "Cradle", seriesPosition: "8"}, true},
	{"range: a date is not a range", "Wayward Pines: Welcome Home", "Blake Crouch",
		"Blake Crouch - Wayward Pines 03-08-2014 (epub)",
		bookContext{seriesTitle: "Wayward Pines", seriesPosition: "1"}, true},

	// Known limits: shapes the sibling rule does not read, kept as on main.
	{"known limit: sibling stored with the series in brackets after it", "Fate of the Jedi: Abyss", "Troy Denning",
		"Star Wars - Fate of the Jedi - Vortex by Troy Denning",
		bookContext{otherTitles: []string{"Vortex (Star Wars: Fate of the Jedi, #6)"}}, true},
	{"known limit: sibling stored with the franchise only", "Fate of the Jedi: Abyss", "Troy Denning",
		"Star Wars - Fate of the Jedi - Vortex by Troy Denning",
		bookContext{otherTitles: []string{"Star Wars: Vortex"}}, true},
	{"known limit: sibling's own word is a main title word", "Wayward Pines: osa I", "Blake Crouch",
		"Blake Crouch - Wayward Pines - Wayward (epub)",
		bookContext{otherTitles: []string{"Wayward Pines: Wayward"}}, true},

	// Controls kept from the first version of this fix.
	{"control: own release", "Fate of the Jedi: Abyss", "Troy Denning",
		"Star Wars - Fate of the Jedi - Abyss by Troy Denning",
		bookContext{seriesTitle: "Fate of the Jedi", otherTitles: []string{"Fate of the Jedi: Vortex"}}, true},
	{"control: one word library title does not count", "X-Wing: Iron Fist", "Aaron Allston",
		"Aaron Allston - X-Wing Rogue (epub)",
		bookContext{otherTitles: []string{"Rogue"}}, true},
	{"control: library title inside wanted title", "Fate of the Jedi: Abyss", "Troy Denning",
		"Star Wars - Fate of the Jedi - Abyss by Troy Denning",
		bookContext{otherTitles: []string{"Fate of the Jedi"}}, true},
	{"control: release names full and sibling title", "Fate of the Jedi: Abyss", "Troy Denning",
		"Fate of the Jedi: Abyss and Vortex by Troy Denning",
		bookContext{seriesTitle: "Fate of the Jedi", otherTitles: []string{"Fate of the Jedi: Vortex"}}, true},
	{"control: sibling and another number", "Cradle: Wintersteel", "Will Wight",
		"Will Wight - Cradle 05 - Ghostwater (epub)",
		bookContext{otherTitles: []string{"Cradle: Ghostwater"}}, false},
}

func TestColonPrimaryTitleRejectsLibrarySibling(t *testing.T) {
	for _, c := range colonSiblingCases {
		t.Run(c.name, func(t *testing.T) {
			got := batchVerdicts(c.title, c.author, []string{c.release}, c.bc)
			reason, present := got[c.release]
			if !present {
				t.Fatalf("release missing from verdicts")
			}
			if kept := reason == ""; kept != c.wantKept {
				t.Errorf("wanted %q, release %q: wantKept=%v, got %q", c.title, c.release, c.wantKept, reason)
			}
		})
	}
}
