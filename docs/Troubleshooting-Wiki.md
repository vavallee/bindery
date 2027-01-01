# Troubleshooting

Solutions to recurring problems, organised by symptom. Add new entries here as patterns come up in support.

## A release names a different book or author

Release matching rejects extra meaningful words inside a requested title and
preserves its numbers: `12 More Rules for Life` cannot satisfy `12 Rules for Life`,
even when both name the same author. An explicit trailing `by Author` or
`Title - Author` credit that conflicts with the requested author is also rejected.
Title-only releases, connecting words, file-format labels and narrator credits
remain supported. Unrecognised trailing text can be conservatively rejected;
inspect the release's title and author rather than relying only on shared words.

When a filter is wrong about a release you can see, you do not have to wait for
a fix. The book page's interactive search keeps what the title and author check
and the language filter removed in a **Filtered** section under the results. It
is collapsed by default, shows the reason on each row, and has the same Grab
button. Releases dropped as not a book (video, a movie or console category, a
raw usenet posting) are listed in the search details panel only.

Releases dropped because their title contains one of your own rejected words
(Settings, Schedules, Downloads, `search.rejectWords`) are listed there too, with
the word that matched. Clear the setting to stop rejecting anything.

### A release names the next book in the series

Matching also reads what comes AFTER your title. A release that has the whole
title and then goes on to name another book is dropped, with a reason in the
search debug view (`GET /search/last-debug`, and the interactive search panel).
Three things drop it:

- **A later series number, when the book has a stored series position.**
  `King of Scars 02 - Rule of Wolves` is not `King of Scars` (position 1). A
  number of 2 or more straight after the title (also `[Rotten School 12]`,
  `Series Book 3`, `Series #3`) that differs from the stored position drops the
  release with the reason `release names a different series number after this
  title`. It only counts when the number ends the name, is followed by
  punctuation (a dash, colon, comma, semicolon, bracket, or a period and a
  space), or sits behind a marker word (book, vol, volume, no, number, episode,
  tome, band, part) or a `#`. A number followed by an ordinary word is a count
  and never drops a release: `Title 12 files`, `Title 4 mp3`, `Title 24 bit`,
  `Title 3 Tapes`, `Title 2 vols`, `Title 2 CD`, `64 kbps`, `12 hours`. A
  capital roman numeral from `II` to `XXX` counts as a number in the same
  places (`Mistborn III` at position 2 is dropped). A lone `I`, `V` or `X` is
  never read as a number that drops a release (they are the pronoun and author
  initials, as in `V. E. Schwab`); they only count as the wanted number that
  keeps one, behind a marker word or at the end of the name (`Alpha Book V`),
  lowercase is never read, and nothing is read after a wanted title that itself
  ends in a roman numeral (`Henry V`, `Rocky II`).
- **Another of the author's titles.** If one of the author's other books in your
  library appears in the words after the title, the release is dropped with
  `release names another title after this one`. A title before yours
  (`Belgariad 2 - Queen of Sorcery`) is a series prefix and is fine. Only
  library titles of two or more significant words count, and the rule is off
  when the wanted book is itself a set (a set release lists its books). A
  library title is also not read as "another title" when it equals, contains or
  is contained in the book's own series title (releases write `Title (Series
  #N)` and `Title - Series N`), when it contains the wanted title (`Dune
  Messiah` for `Dune`), or when the wanted title contains it. A library title
  that is directly followed by a number, or by a marker word and a number
  (`Rotten School 12`, `The Dark Tower 1`, `Rotten School Book 12`), is a series
  label and not another book, even when the wanted book has no series link. So
  is one inside brackets or parentheses (`(The Dark Tower)`), one followed by a
  series word (`The Dark Tower Series`, Trilogy, Saga, Cycle, Chronicles), and
  one followed by a capital roman numeral (`The Dark Tower III`). A number of
  four digits is a year, not a label.
  A subtitle that Bindery only read off numbered library books is not counted
  as another book when at least two library books with different numbers carry
  it (`The Primal Hunter 14: A LitRPG Adventure` and `The Primal Hunter 15: A
  LitRPG Adventure` give the shared tagline `A LitRPG Adventure`), the release
  carries the wanted book's own number right before it (`The Primal Hunter 16: A
  LitRPG Adventure`), no library book has that number, and the release does not
  name a box set, omnibus or range. A subtitle on one library book alone stays
  another book, because it may be that book's own title.
  The same shared tagline after a dash and no author (`The Primal Hunter 16 -
  A LitRPG Adventure [M4B]`) is kept instead of being refused as a different
  author, when the wanted title ends in the book's own number, at least two
  library books with different numbers, all lower than that number, carry the
  tagline, and the library does not hold the tagline as a book of its own. Only
  a file format (`M4B`, `M4A`, `MP3`, `EPUB`, `PDF`, `AZW3`, `MOBI`, `FLAC`) or a
  year from 1900 to the current year may follow the tagline. Anything else,
  including a name of any length, a number, `Book`, `Part`, `Vol`, `Complete`,
  `Unabridged`, a language word or a range, still gives the different author
  reason. Because the tagline must be carried by two or more library books
  numbered below the wanted book, this helps the newest volume of a series and
  stops helping once a later volume carries the same tagline. Known limit: if
  the library holds the same book twice under different numbers below the
  wanted one (`2: Golden Son` and `5: Golden Son`), `Title 7 - Golden Son [M4B]`
  is kept; the risk is low because the release carries the wanted number.
- **A longer title.** A release whose title carries on past yours with a
  connecting word (of, and, or, in, on, at, to, for, from) and then a title
  word is a different book: `Pride and Prejudice and Zombies` for `Pride and
  Prejudice`, with the reason `release title runs on past this title into a
  longer one`. It drops only when every place the release has your title runs
  on. A language, a format or the author's name after the connecting word is
  fine, and so are a colon, dash or bracket before it (`Learning and Memory:
  From Brain to Behavior`), your title's own last words or subtitle (`Worth
  Dying For`) and an alternate `or` title (`Twelfth Night, or What You Will`).
  One-word titles get the same check in the title match itself, with the
  general reason.

Numbers that are not series numbers never drop a release: `01` (the first book),
`Part 1 of 2` and `Book 2 of the Stormlight Archive` (a number followed by
"of"), a four digit year, and a number equal to the book's own position (or
inside a stored range such as `1-3`).

Three narrower drops use two pieces of evidence, or an unambiguous opening:

- A number followed by a year (`Hawk.2.2021`) is read as a series number only
  when the release also names another of the author's library titles before
  yours (`City.Of.The.Dead...Hawk.2.2021` for `Hawk`, book 1).
- A library title that is yours with words in front of it (`More Tales of the
  Black Widowers`) drops a release only when the release also numbers the
  series with a different position (`[Black Widowers 02] - More Tales of the
  Black Widowers` for book 1) and never carries your title on its own. A series
  or franchise prefix with punctuation (`Star Wars: ...`) and an author's
  possessive (`Tom Clancy's ...`) are not read this way.
- A release name that opens with `Summary of`, `Summary and Analysis of`,
  `Study Guide for` (or `to`, `of`) or `Workbook for` followed by your title is
  dropped with `release is a summary or study guide of this book, not the book`.
  The same words anywhere else (`Dune (with Study Guide)`) drop nothing.

When the book has no stored position but its own title numbers it (`Corruption
Wielder: Book 1`, `Stone vs. Viper, Book 2`), that number stands in for the
position, so `Corruption Wielder 04` and `Stone vs. Viper 15` are dropped with
the same reason. The number may follow the whole title or just its main title.

**The limit that matters most:** with no stored series position and a title that
carries no volume number, a number after the title is not judged by the filter, because nothing in the release name can tell
`Title 02 - Rule of Wolves` from `Title 02 - Scott Brick` or `Title 02 -
Dramatized`. Such a release is caught only through a library title after the
number. So `Rotten School 12` and `Percy Jackson and the Olympians 04` are
caught only when the book has a series position (it comes from the series data,
see the Hardcover series page) or the later book is in your library. Set the
series position on the book to turn the number check on.

Such a release is not dropped but ranked lower: with no position, a plain title
may be any volume (`Words of Radiance #2` is the right release for `Words of
Radiance`). A release that names a volume of 2 or more straight after the title
(`Title 02`, `Title 2 by Author`, `Title Book Four`) loses 150 points of score,
so an unnumbered or `1` release of the same quality is picked first. If it is
the only release offered it is still offered, and still grabbed.

Stored series position and release numbering can disagree, and Bindery cannot
tell which is right: Discworld book 4 stored as position 1 of the `Death`
series is judged against `Mort 04` and dropped. Only the book's primary series
position is used. If a book is wrongly dropped for this reason, correct or clear
its series position. A different book whose title really ends in a number (`Rule
of Wolves 2`) is read as a series label by the library title rule and is not
caught.

What else this does not catch: a later book that carries no number and is not in
your library (`Title - Some Other Book`), a library title that is the wanted
entry's own subtitle or member when the entry is a series (`Mistborn - The Final
Empire` for a bare `Mistborn` entry with `The Final Empire` in the library, `The
Lord of the Rings - The Fellowship of the Ring`), a number joined to the title
without a separator the filter can read (`Title2`) or written as a word (`Title
Two`), and a release that extends the wanted title into another book's title
(`Frank Herbert - Dune Messiah` is still approved for `Dune`; the title checks
above only stop it when the title is followed by a connective and more words).
A release that names your book and then another one after a connecting word
(`Pride and Prejudice and Persuasion`) is dropped too, unless the other book is
in your library (whole, or after its series name) and the library title rule
above does not drop it.

### A release has the main title but not the subtitle

A book stored as `Main: Subtitle` is also matched on its main title alone,
because releases often drop the subtitle (`The Hobbit` for `The Hobbit: Or There
and Back Again`). That reading is now held to the same checks as the full title,
and three more:

- If another result in the same search carries the whole title, a main title
  only release is dropped with `release carries only the main title, and
  another result carries the full title`. The other result counts only when it
  is the same media type (audio against audio, ebook against ebook, judged by
  the format words; a release with no format word, or with both kinds, never
  triggers the rule), is the book itself (nothing but release furniture after
  the title, and no summary, analysis, study guide, workbook, companion, review,
  notes, guide or highlights wording), and is approved on the full title. So a
  summary epub or a study guide pdf never hides an audiobook. Ranking is left
  alone: a main title only release that survives is ranked like any other.
  A release that names the subtitle too (`Prelude to Foundation`) is not a main
  title only release.
- A subtitle that only numbers the book as the first (`Dune: Part One`, `Foo:
  I`, `Foo: 1`, `Wayward Pines: osa I`) is exempt, because releases drop such a
  subtitle as a matter of course. The exception is a release that names a later
  number right after the main title (`[Wayward Pines 02]`), which is dropped
  with `release names a different series number after this title`. A count
  such as `2 of 3` is not a number here.
- A main title only release that also names another of the author's library
  books is dropped with `release carries only the main title, and names another
  of the author's books`, wherever that title sits (`Mercy Kill Star Wars
  X-Wing` for `X-Wing: Iron Fist` with `Mercy Kill` in your library). A library
  title counts only when it has a word of its own beyond the wanted title, its
  main title and its series, and that word is not a number, a volume word, an
  edition word or the author's name. So `Mistborn 1`, `Overlord, Vol. 1`,
  `Star Wars: X-Wing` and `Star Wars: Fate of the Jedi` are the wanted book's
  series written another way and never count. A series number in the library
  title is ignored, so `Fate of the Jedi 6: Vortex` matches
  `Fate of the Jedi - Vortex`. The series in brackets does not hide the name after it:
  `Will Wight - [Cradle 05] - Ghostwater (epub)` is dropped for `Cradle:
  Wintersteel` with `Cradle: Ghostwater` in your library. One word library
  titles never count, and neither does a library title used as a series label
  in the release (its own words inside brackets, or followed by a number:
  `(X-Wing Rogue Squadron)`, `Rogue Squadron 6`). The rule is off for a
  wanted omnibus, whose releases list the books it holds: a wanted title that
  names a set (`Mistborn: The Original Trilogy`, `The Expanse: Books 1-3`), a
  stored position that is a range (`1-3`), and a release that is several
  books. A release is several books when it carries a range right after the
  main title that holds the stored position (`[Cradle 07-09]` for book 8) or
  when nothing is stored, a pack marker (`Books 1-3`, `Omnibus`), or when it
  lists two or more of your library books as items of a list (`Cradle -
  Unsouled, Soulsmith, Blackflame`, also with `&` or `and`) and the wanted
  book has no single stored position. With one stored position, a range or a
  list that leaves the wanted book out is still dropped (`[Cradle 01-03] -
  Unsouled, Soulsmith, Blackflame` for book 8), and a second book named only
  in brackets or as one stray word does not count. Shapes this does not read,
  so such a release is still kept: a library title that puts the series after
  the name (`Vortex (Star Wars: Fate of the Jedi, #6)`), one that names only
  the franchise (`Star Wars: Vortex`), one whose own word is already a main
  title word (`Wayward Pines: Wayward`), and a release that writes a one word
  title before the main title (`Vortex (Fate of the Jedi 6)`).
- With a known series position, a decimal series number right after the main
  title that is not this book (`[A Thousand Li 03.5]` for book 4) is dropped
  with `release names a different series number after this title`. A calibre
  style `08.0` reads as 8, so it is kept for book 8. Dates (`12.05.2014`) and
  sizes (`1.5 GB`) are not read. A range on its own after the main title is
  kept, since it is as often an audiobook's tracks (`The Hobbit 02-24 (mp3)`,
  `Discworld 1-24 MP3`); it counts only beside another library book, as
  above. Part, disc and episode ranges (`Part 1-2`) and dates are not read as
  ranges.
- When the main title is the book's series name (`Mistborn: The Hero of Ages`
  in `Mistborn`; a leading `The` and a closing `Series` or `Saga` are ignored)
  and the stored position is a single number of 2 or more, a release has to
  carry that number or a word of the subtitle. Otherwise it is dropped with
  `release carries only the series name, and neither this book's number nor its
  subtitle`, so `Mistborn (2012)` and `(Mistborn 1)` no longer pass for book 3.
  The number may sit anywhere and be written any common way (`Teil 3`, `Saga
  03`, `bk3`, `III`, `Third`). The subtitle also counts written as one word
  (`HeroOfAges`). Ranges, decimals and releases that read as a set
  are left to the rules above. Book 1, and a book with no stored position (often
  a collection or a side story), are still matched by the bare series name,
  because nothing in the release says which book it is.
- A main title only release is dropped with `release carries only the main
  title, but this book is a later entry or the main title is another of the
  author's books` in two cases, both positive evidence: the main title is itself
  the title of another of the author's books in your library (`Legion` for
  `Legion: Skin Deep`), unless that library title equals, contains or is
  contained in the book's own series title; or the book's subtitle numbers it 2
  or more (`Dune: Part Two`) and the release names a different number (`Dune
  III`). A stored series position of 2 or more is NOT a reason by itself: the
  plain `Author - Caliban's War (epub)` release of `Caliban's War: A Novel` is
  kept at any position. A release is kept if it carries the wanted number right
  after the main title, written as `2`, `02`, `Book 2`, `#2`, `Vol. 2`, a
  capital roman numeral (`II`), a number word after a marker (`Book Two`), or a
  season or series form (`S1 Part 2`, `Series 02`, `Season 2`).
- The series number and other title checks above also read what follows the
  main title, so `The High Druid of Shannara 3 - Straken` is not `High Druid of
  Shannara: Jarka Ruus`. When the wanted book has a known series position,
  this also catches a bare number before the author, such as
  `Mage Tank 3 by Cornman` in a search for book 1.

- A bare series entry is not its numbered volumes. When the wanted title has no
  series position but your library already holds `Rotten School #12 - Battle of
  the Dum Diddys` under the same author, `R L Stine - [Rotten School 12] -
  Battle of the Dum Diddys (epub)` is dropped for the wanted `Rotten School`
  (`release names a different series number after this title`), and so is the
  plain `Rotten School - Battle of the Dum Diddys`. Only a library title that
  starts with the wanted title and a number of 2 or more counts, so titles that
  end in a number, such as `Catch-22` or `Apollo 13`, are unaffected.
  A stored series position switches this off, so a duplicate row never hides
  the wanted volume's own release. The same goes for a library title with the
  series prefix and no number: with `Rotten School - Punk'd and skunked` in
  the library (excluded books are not listed, so the standalone `Punk'd and
  Skunked` row does not help), `R L Stine - [Rotten School 11] - Punk'd and
  Skunked (epub)` is dropped for the wanted `Rotten School` (`release names
  another title after this one`), whichever way the apostrophe is spelled.
  The prefix must be followed by a dash, colon or bracket. A suffix that
  describes an edition is not read as a book: one that starts or ends with a
  word for edition (`German Edition`, `Edicion en Espanol`, `Deutsche Ausgabe`,
  `Norsk utgave`), starts with an ordinal or a language name (`10th Anniversary
  Edition`, `Second Printing`), mentions an anniversary, or is made only of
  words such as `Large Print`, `Movie Tie-in` and `A Novel`. A library title
  that is the same book written with its subtitle (`Sapiens: A Brief History
  of Humankind` next to `Sapiens`, a duplicate from another provider) never
  rejects the release that carries the whole title straight after the wanted
  one, in any punctuation (`Sapiens - A Brief History of Humankind`). Only
  connecting words (the, a, an, and, or, of, in, to, by, for, with, at, from,
  on) may sit between the two; a number, a roman numeral, a short word such as
  `Mr`, or a number before the wanted title (`11 - Rotten School - ...`) still
  counts as another book. If the library also holds the subtitle as a book of
  its own, that book still counts. Searching for `Punk'd and Skunked` itself
  still finds these releases.

- Known trade-off of the two rules above: with a library title
  `Dune 2 - Illustrated Edition` and no stored position, the plain `Dune -
  Illustrated Edition (epub)` is dropped for the wanted `Dune`, because the
  words after the number count as another title. Known misses that stay kept,
  as on main: a number after the suffix (`Punk'd and Skunked - Book 11`,
  `#11`), a backtick used as the apostrophe, and a real book whose suffix
  starts with an ordinal or a language name or reads like an edition (`Second
  Foundation`, `Edition Zero`, `Anniversary Waltz`).

The limit: with no series position, no library title that matches the main
title, and no full title among the results, a lone `Legion (2012)` is still
approved for `Legion: Skin Deep`. Nothing in the release or the library says
otherwise, and Bindery drops releases only on positive evidence. Having the
main title's own book in your library turns the rule on.

Two more limits. A subtitle that numbers the book 2 or more (`Dune: Part Two`)
drops a release only when the release names a different number (`Dune III`);
the plain `Dune (Unabridged) MP3` is kept, the same as the plain release of
`Foundation and Empire: Book Two`. That number is read with the same count guard
as above, so `64 kbps` or `24 bit` is not a different number. And when the
book's series is linked, a library entry that carries the series name is not
read as "another book": `Frank Herbert - Dune (epub)` is approved for the wanted
`Dune: Messiah` at position 2 when the series is `Dune Chronicles` and the
library holds `Dune`.

### A title says "Book One" and the release says "Book 1"

A spelled out number straight after a volume word (book, volume, vol, part,
episode, season, year, arc; one to twenty) and its digit are treated as the same
position, in both directions. A book called `Path of the Deathless Book One`
matches a release named `Path of the Deathless Book 1`, and the reverse.

- **Search.** Indexers that need every query word in the release name return
  nothing for `Book One` on every tier. When a whole search finds nothing
  relevant, Bindery sends ONE more query per indexer with the digit form
  (`Path of the Deathless Book 1`, title only). A title without such a number
  word, and a search that already found its book, never pays for it. A book that
  stays unfound pays that one extra query per indexer on every scheduler cycle. The query
  shows in the debug panel's indexer row as `numberWordQuery`, with
  `numberWordResults` for what it returned, and `numberWordError` if that query
  failed (the search itself carries on).
- **Apostrophes.** Some indexers return nothing for any query with an
  apostrophe in it. When a search for a title such as `Carl's Doomsday Scenario`
  still has nothing relevant after the tiers and the digit query above, Bindery
  sends up to two more title only queries per indexer: the apostrophe removed
  (`Carls Doomsday Scenario`) and the apostrophe read as a space with a
  possessive `s` dropped (`Carl Doomsday Scenario`). A book that stays unfound
  therefore costs up to six queries per indexer per search instead of four, on
  every scheduler cycle, and each one counts against the indexer's daily query
  cap. They show in the debug panel's indexer row as `apostropheQueries`, with
  `apostropheResults` for what the kept spelling returned and `apostropheError`
  if one failed. Nothing more is sent to an indexer after a failure, and a rate
  limit on one of these queries puts the indexer in cooldown like any other.
  Spellings that would leave next to nothing (`It's` as `Its`) are not sent.
- **Abbreviated volume markers.** A title such as `Under the Oak Tree (Novel),
  Vol. 1` never matches an indexer that needs every query word in a release
  named `Under the Oak Tree: Volume 1`, because `Vol` is not `Volume`. When a
  search still has nothing relevant after everything above, Bindery sends ONE
  more title only query per indexer with the marker spelled out (`Under the Oak
  Tree, Volume 1`). `Vol` and `Vol.` become `Volume`, `Bk` becomes `Book` and
  `Pt` becomes `Part`, and only when a digit follows, so `Volcano 1` and `Chapter
  2` are left alone. A title that already says `Volume`, or has no marker, never
  pays for it, and it counts against the daily query cap like any other query. It
  shows in the debug panel's indexer row as `volumeMarkerQuery`, with
  `volumeMarkerResults` and `volumeMarkerError`. The reverse direction (`Volume`
  to `Vol.`) is not sent.
- **Subtitle only query.** A title such as `Path to Transcendence, Book 1: Will
  of Mana` is sometimes listed as `Will of Mana by Ryan Arelius`, and an indexer
  that needs every query word in the release name returns nothing for a query
  that carries the series and position. When a search still has nothing relevant
  after everything above, Bindery sends ONE more query per indexer made of the
  author's surname and the subtitle (`Arelius Will of Mana`). It counts against
  the daily query cap like any other query, and shows in the debug panel's indexer
  row as `subtitleQuery`, with `subtitleResults` (results kept) and
  `subtitleError`. It is skipped when a relevant result exists, and after an
  earlier extra query failed or hit the cap. It is also not sent when:
  - The part before the first colon does not end in a position number (`Book 1`,
    `Feral Mage 4`, `Book One`). `Dune: Messiah` and `Dune: Part Two` are not
    sent, because the relevance filter would not approve `Messiah by Frank
    Herbert` for them anyway.
  - The subtitle has fewer than two significant words (three letters or more, not
    `the`, `of`, `and` and the like), so `Mana` alone, `Go` and `To Be Or` are not
    sent. A subtitle made only of generic words (`A Novel`, `Book Two`, `Volume
    3`, `Omnibus Edition`) is not sent either, since it would match every book by
    the author.
  - The title has no author, an author such as `Various`, or one with only an
    initial.

  What the query holds: only the first colon splits, and the text after it is sent
  as written, later colons included (`Series 2: A Big: Small Thing` by Ann Lee
  sends `Lee A Big: Small Thing`). A trailing ` - tag` is cut (`Will of Mana - A
  LitRPG Adventure` sends `Will of Mana`), a leading `The` is left out, and `&`
  and `and` are left out, so both spellings of a release are found. The surname is
  the last word of the first listed author, after notes in brackets
  (`Ann Lee (Narrator)`) and `Jr.` are dropped; for a list (`A & B`, `A, B`, `A
  and B`) it is the first author's.

  A result from this query is kept only when all of these hold:
  - The name holds the whole subtitle as consecutive words.
  - Before the subtitle there is only the author's name, `by` or a language or
    format tag (`ENG`, `M4B`, `epub`, a year); a leading `The` is allowed when the
    subtitle starts with it.
  - After it, outside brackets, there is the author's name, `by`, a tag, or, once
    the author's name has been seen, a credit that ends the name: `narrated by`,
    `read by`, `performed by`, `with`, or `and` or `&`, followed by two to four
    capitalised name words (`van`, `von`, `de`, `la`, `del`, `der`, `bin`, `Jr`
    and the like may be lowercase), with no stop word (`the`, `of`, `a`...) and no
    digit. One word (`with Dragons`) is refused. Any other word or a number
    refuses the release.
  - After it, a `[...]` or `(...)` segment is accepted only when EVERY word in it
    is a known tag: a format (`M4B`, `MP3`, `epub`, `PDF`...), `audiobook`,
    `ebook`, `unabridged`, `retail`, `complete`, `Audible`, `English`, `ENG`, `US`,
    `UK`, a year, a duration (`12h 30m`), a bitrate (`64 kbps`), a publisher
    (`Podium`, `Tantor`, `Blackstone`, `Brilliance`, `Recorded Books`, with `Audio`,
    `Publishing` or `Press` after it) or a genre tag (`LitRPG`, `GameLit`,
    `Progression Fantasy`, `Fantasy`, `Sci-Fi`, `Cultivation`). The list is closed
    on purpose: accepting an unknown bracket costs a wrong book, refusing one costs
    a missed grab you can still make by hand. `unabridged` is in, `abridged` is
    not (a different product).
  - The author's surname is a whole word elsewhere in the name, or in the
    indexer's author attribute (`Lee-Smith` is not `Lee`).

  Kept: `Will of Mana by Ryan Arelius [ENG / M4B]`, `Ryan Arelius - Will of Mana`,
  `Will.of.Mana.Ryan.Arelius.M4B`, `Will of Mana by Ryan Arelius, narrated by
  Travis Baldree [M4B]`, `Will of Mana by Ryan Arelius & Jane Doe [M4B]`, `Ryan
  Arelius - Will of Mana [Audible] [M4B]`, `Will of Mana - Ryan Arelius [LitRPG]
  [M4B]`, `Ryan Arelius - Will of Mana (Audiobook) [12h 30m]`. Refused: `Will of
  Mana by Jane Doe` (another author, the loose reading removed in #3268), `Will of
  Mana Rising`, `The Will of Mana Wars`, `Will of Mana 2`, `Will of Mana Companion
  Guide`, `(Other Saga Book 5)`, `Dragon Saga, Book 1 Will of Mana`, an omnibus,
  `(German)`, `[Vol. 1]`, `[Sequel]`, `[Companion]`, `[Prequel Novella]`, `[Study
  Guide]`, `[Abridged]`, `(Graphic Novel)`, `(Movie Tie-In)`, `with Dragons`, `and
  the Dragon Queen`. The usual relevance filter still judges what is kept.

  Known limits: a release that spells the position another way (`Fifth` for
  `5th`), writes an apostrophe as a space, names the author only by a non-Latin
  alias, carries `[Vol. 1]` or a bracket with a publisher or tag not in the list,
  or credits a narrator in lowercase scene style is refused. A credit such as `...
  and Rising Storm` (two capitalised words) can still pass, because a name cannot
  be told apart from a title fragment; the author check and the relevance filter
  still judge it. A different author with the same first
  name and surname is not told apart. If the cascade already returned something
  that looks relevant (another book of the same series, say), this query is not
  sent.

  Cost: a failing search on a qualifying title costs one extra query per indexer,
  and the wanted sweep repeats it each time, with no per book backoff (the 90
  second query cache does not span sweeps). 1,000 unfindable qualifying books on 5
  indexers at the default 12 hour sweep is about 10,000 extra queries a day,
  bounded by each indexer's daily query cap.
- **Relevance.** A different position still does not match: `Book One` is not
  `Book 10`, `Book 2` or `Book Two`, and the part and set rules (`Book 1 of 2`,
  `Part 3 of 5`, box sets) judge a `Book One` title exactly as they judge `Book 1`.
- **Not covered.** Ordinals (`First Book`, `Book 1st`), numbers above twenty and
  compound numbers (`Book Twenty One`), and roman numerals.

### A search result is one chapter of an audiobook

Some usenet posts carry a single chapter, such as `Terry Goodkind - SOT06 Faith
of the Fallen Ch63 of 71.mp3`. Bindery drops these before relevance matching,
with the reason `looks like one chapter or part of a larger post (Ch NN, NN of
MM)` in the search debug view (stage `usenet-junk`). The same filter runs on the
free text Search page. A title is a fragment when it has either:

- a chapter marker, `Ch`, `Ch.` or `Chapter`, straight before a number (`Ch63`,
  `Ch. 5`, `Chapter 12`); or
- `NN of MM` with MM of 10 or more (`12 of 40`, `Part 3 of 12`), unless the word
  before NN numbers a book in a series: book, bk, vol, volume, series, no,
  number, novel, tome, band, season, episode, issue, disc, cd, or a `#`
  (`Book 3 of 12`, `Vol 2 of 10`, `Tome 03 of 41`),

and it names an audio format (mp3, m4a, m4b, flac, ogg, aac, wav, wma, opus) or
no format at all. A title that names an ebook format (epub, epub3, kepub, mobi,
azw, azw3, kfx, pdf, doc, docx, html, htm, ebook, lit, prc, djvu, cbr, cbz, fb2,
rtf, txt) is never dropped by this rule. An underscore counts as a space, so
`Author_Title_Ch63_of_71_mp3` is dropped like the dotted form. The rule is exact
about counters: a bare `NN of MM` with MM under 10 is kept by this rule (the
part rule below covers `Part 1 of 2` for audiobooks); a chapter marker or `NN of
MM` with MM of 10 or more is dropped unless an ebook format or a series count word spares it.

One more shape is dropped for audiobooks: a single part of a set. Bindery
imports one grab as one book and cannot join several grabs, so `Part 3 of 5`,
`Pt 2 of 3`, `Disc 2 of 4`, `CD 3 of 8`, `Part 2 of 2`, and a counter in
brackets such as `(2 of 2)` or `[1 of 3]` are partial books. This is how a
dramatized recording posted as two torrents looks, for example `Morning Star (2
of 2) by Pierce Brown [ENG / M4B]` next to the complete `Morning Star by Pierce
Brown [ENG / M4B]`. The reason shown in the search debug view is `looks like one
part of a multipart audiobook set (Part N of M, or N of M in brackets), which
Bindery cannot assemble`. The rule is narrow:

- the counter must come straight after part, pt, disc, disk or cd, or sit alone
  inside parentheses or square brackets. The total must be from 2 to 99 and the
  number from 1 up to the total, so `(2 of 2024)` is a year and not a set, and a
  bare `3 of 5` with no brackets is not a part;
- a series count word straight before the counter means a place in a series and
  keeps the release: `Book 1 of 6`, `Red Rising (Book 1 of 6)`, `Red Rising
  Book (1 of 6)`. A bare `(1 of 6)` with no such word is dropped;
- it applies to a title that names an audio format, or to one that names no
  format when the search is for an audiobook. An ebook format in the name, or an
  ebook search with no audio format in the name, is never affected;
- a name with `all parts` or the word `complete` (`Disc 1 of 8 Complete`,
  `Complete (1 of 2) M4B`) is kept as the whole set. `Unabridged` does not
  count, because single parts are often labelled unabridged;
- a counter that the wanted book's own title contains is kept.

The rule applies to torrent results as well as usenet ones. The price is that a
recording posted as one whole under `Part 1 of 2` or `(1 of 2)` is no longer
eligible. Before this rule covered two part sets, `Part 1 of 2` was kept on the
guess that it was one recording split in two. These drops are listed in the
search debug view only, they are not offered under Filtered on the book page.
Lone parts it does not recognise, and so keeps: `Part 3/5`, `3/5`,
`Part III of V`, `Vol 3 of 5`, `Part One of Two`, and a title whose last word
before the brackets is a series word (`The Book (2 of 2)`).

The file size is not used. A fragment is recognised by its name only, so an
ebook with a chapter counter and no format word in its name is dropped too.

What this does not catch: a fragment posted as a bare `3 of 8` with no part
word, a fragment with
only a bare number and no counter word, and a fragment named in another
language. It can wrongly drop a whole release whose own title contains `NN of
MM` with MM of 10 or more, no ebook format and no series count word in front
(`12 of 56 Stories`, `Discworld 03 of 41`).

These checks use the release name. They do not open the download. A separate
check does, once the download has finished: Bindery compares an EPUB's own title
and author with the book it was grabbed for, and for an audiobook compares the
audio tags of its files with the book. It is set per format under Settings,
File Naming (`import.ebook.content_check` and
`import.audiobook.content_check`), defaults to
`warn`, which imports the file and records what it found on the History row and
in webhooks as `contentCheck`, and only refuses a download in `block` mode. See
[the User Guide](User-Guide-Wiki.md) for what counts as a mismatch. Nothing
repairs an existing incorrect import. If a previously imported file is another
book, use **Fix match** to assign it to the correct book before requesting a
replacement for the original.

### An import was blocked because the file looks like a different book

The message names what was found and what the book is. For an ebook, for example
`the file says it is "Mary and Mr Eliot: A Sort of Love Story" by Mary Trevelyan,
but the book is "Mary, Mary: Alex Cross, Book 11" by James Patterson`. For an
audiobook, `the files contain Corralled (9), Coming Home to Myself (8), but the
book is "Chase" (2 of 19 tracks match)`, with the number of files in brackets.
The release is already on the Blocklist and the book is still Wanted, so the
next search picks another release.

- **The file really is the book** (a mislabelled or foreign language edition, a
  file whose metadata or tags are wrong): use **Match to book** on the Queue row.
  That keeps the file and skips the check.
- **The author is a pen name** (ebooks): add it as an alias on the author, and
  **Retry import** will accept the file.
- **An audiobook is the right book but its tags disagree with each other** (some
  files carry a retitled or regional album name): use **Match to book**. A
  folder whose every file carries the same other title is not blocked, since
  that is what a translated edition looks like.
- **You would rather be warned than blocked**: set the check to `warn`. The
  import goes ahead and the History row shows what was found.


### What the content check does not catch, and where it can be wrong

Use `block` with care. The check compares what the file says about itself, so it
inherits whatever that data gets wrong. Known limits:

- **Spelling variants of a name or title that Bindery does not fold**: a
  distant transliteration on a retitled edition (`Schuld und Suehne` against
  `Schuld und Sühne` paired with a different author spelling), a different
  English edition title (`Philosopher's Stone` against `Sorcerer's Stone`),
  `1984` against `Nineteen Eighty-Four`, or a real name against its pen name
  when no alias is recorded (`Eric Arthur Blair` for `George Orwell`). Aliases
  fix author spelling variants and pen names. When the title matches, local and
  transliterated author spellings (`Lev Tolstoj`, `Lew Tolstoi`, `Dostojewski,
  Fjodor`, `Dostoyevsky, Fyodor Mikhailovich`, `Joerg Mueller` against `Jörg
  Müller`) and spacing or apostrophe variants (`Ursula LeGuin`, `Flannery
  OConnor`, `Don De Lillo`) are accepted, and unsure surname matches stay
  uncertain (warn only on ordinary imports; upgrades still refuse any finding).
  A variant title with a matching author is never flagged
  unless the title is another book in that author's catalogue. Where it
  matters, leave the check on `warn`.
- **A download that is wholly one other book**: an audiobook folder whose every
  file carries one other title passes, because that is what a translated or
  retitled edition looks like. In `warn` and `block` the `contentCheck` object
  then carries `retitled` with the title and file count, and History shows a quiet
  line, but nothing is blocked.
- **`Dune` against `Dune Messiah`**: a short wanted title is supported by any
  title that contains it as whole words, by design, so this passes.
- **Multi-part single books** such as The Lord of the Rings or The Chronicles of
  Narnia, which are one catalogue book whose files may carry the parts' titles.
- **Transliterated and non-Latin editions** never flag; a wrong book in another
  script is not caught either.
- **Sampling**: more than 500 audio files are sampled evenly, and two adjacent
  foreign files can fall between samples.
- **Formats that are not read**: `.wma`, `.aac` and `.wav` audiobook files carry no
  tags the check reads, so they fail open, as do unreadable files.
- **A wrong book with a placeholder creator** (Unknown, calibre, a publisher)
  imports even in `block` mode when its title agrees or shares a four-letter word
  with the wanted book, because a creator that names nobody can never count as a
  conflicting author (a placeholder creator paired with a completely unrelated
  title still flags).
- **A small foreign share is treated as strays**: files that do not support the
  book must be at least 5 percent of the tracks read, so 30 foreign files in 700
  do not flag the folder.
- **A wrong book in another script never flags**, in either check.
- **Numeric titles and short number words**: a wanted title like `Slaughterhouse 5`
  is read as equal to `Slaughterhouse Five`, so titles that differ only by a number
  word and a digit are the same to the check.
- **Hung network shares can exceed the budget**: a read already in flight is not
  interrupted, so the 30 second audiobook budget is checked between files.
- **Publisher style creators that are not on the short list** (`Penguin Books`,
  `Baen Books`, `DAW Books`, `Scholastic Press`, `Penguin Group USA`, `Pearson
  Education`, `Pan Macmillan`, `Random House Audio`, `Harlequin`) are read as
  authors when the title also disagrees. Only the explicit publisher list and
  the endings Inc, Ltd, LLC, GmbH, Publishing, Publishers and Group count as no
  creator there, so a wrong title with such a creator can flag. On a matching
  title, a creator that looks like a publisher or imprint (`Ace Books`,
  `Gollancz`, `Standard Ebooks`, and similar imprint credits) stays uncertain
  and only warns on ordinary imports (upgrades still refuse any finding).
- **Release group stamps in an audiobook album** such as `Downloaded from
  rutracker.org` or `[example.com] Dune` can count as another title, because only
  `www.`, a scheme, a word with two or more dots or a lone domain is read as a web
  address.
- **A release with more than 20 EPUBs** is not judged at all (the note says
  `truncated`), since a verdict on a prefix could condemn the right book.
- **Short story and compilation titles** that are not worded as one (a single word
  title that is really an anthology) are compared like any book. The compilation
  skip covers omnibus, anthology, short stories, collected and complete works,
  trilogy and similar, `Complete` plus two or three words, `X Y Collection`, and
  `The Best of <the book's author>`.
- **Retry import after a book was matched from the file name**: a download grabbed
  without a book is matched to one from its file or release name, and that match is
  saved on the download. Bindery does not record that it was a guess, so Retry
  import on such a download checks the saved book as if it had been grabbed for it.

### An audiobook never shows up because its name says WEB-DL

Bindery drops a search result whose name carries video markers, so a movie that
shares a few words with your book is never grabbed as its audiobook. The reason
shows in the Filter decisions panel of the search debug view, stage `non-book`.
There are two texts:

- `release name carries video markers (resolution, codec or rip tag)`: the name
  has a resolution (720p, 1080p, 2160p), a video codec (x264, x265, h264, HEVC,
  AVC, AV1, VP9, Xvid), BluRay, HDTV or another rip tag, `SxxExx`, a season or
  `1x05` marker, HDR, UHD, DV, MULTi, SUBBED, a surround layout such as DD5.1,
  DDP.5.1 or AAC.5.1, a streaming service tag such as DSNP or HMAX, or an `.mkv`
  or `.avi` extension. Nothing rescues these, even a name that says audiobook.
- `release name carries a WEB-DL or WEBRip tag and nothing marks it as an
  audiobook`: `WEB-DL` and `WEBRip` alone do not decide, because Nordic and
  German web store audiobook rips are named like
  `Author.Title.2020.DANISH.AUDIOBOOK.WEB-DL-GRP`. The result is kept when its
  name says audiobook (audiobook, hörbuch, hörspiel, lydbog, lydbok, ljudbok,
  audiobog, luisterboek, aanikirja, livre audio, audiolibro, unabridged, `M4B`,
  or `MP3` with narrated) or when the indexer filed it only under audio
  categories (3000 to 3999, not 3020 music video). A name that also carries
  AC3, DTS, DD2.0, NF or AMZN needs the audiobook word in the name itself, the
  category alone is not enough.

A bare `WEB-DL` title with no video tag at all and an audio category is kept.
That is a deliberate tradeoff, taken from the indexer's own statement that the
file is audio. A result the indexer filed under both a video and an audio
category is not kept on the category.

## Bindery will not start after upgrading: "foreign_key_check found N violation(s)"

```
ERROR msg=failed to open database error=run migrations: migration 72: foreign_key_check found 2231 violation(s)
```

Affects **v1.30.1, v1.30.2 and v1.30.3**. Fixed in **v1.30.4** — upgrading is the whole fix, and nothing else is required.

**Your data is fine.** Migrations run in a transaction, so the failed migration rolled back and the database on disk is exactly as it was. Repulling the image does not help, because nothing is wrong with the image: the condition lives in your config volume.

What happened: migration 72 rebuilds two Calibre tables, and its post-rebuild integrity check scanned the **whole** database instead of the tables it rebuilt. Long-running instances carry orphan rows left over from [#1727](https://github.com/vavallee/bindery/issues/1727), where foreign key enforcement could silently switch off and the schema's `ON DELETE CASCADE` rules stopped firing. Those old, unrelated orphans failed a migration that had nothing to do with them ([#1972](https://github.com/vavallee/bindery/issues/1972)). The more history an instance had, the more certain it was to hit this.

### Fix

Upgrade to v1.30.4 or later. The migration now checks only what it changed; pre-existing orphans are logged as a warning and the instance starts:

```
WARN database carries pre-existing foreign-key violations from before this upgrade ... violations=2231 tables="book_files=600, books=200, downloads=831, editions=600"
```

### Optional cleanup

The warning is harmless — nothing is broken and there is no rush — but you can clear the orphans when convenient. Stop Bindery, back up the database, then:

```bash
docker run --rm -v bindery-config:/config ghcr.io/vavallee/bindery:latest db-check
docker run --rm -v bindery-config:/config ghcr.io/vavallee/bindery:latest db-repair --yes
```

Bare-metal: `bindery db-check` / `bindery db-repair --yes` (add the database path as an argument if it isn't at `BINDERY_DB_PATH`).

`db-check` lists every affected row (table, rowid, missing parent) and changes nothing. `db-repair` replays the delete rule the schema declares — `ON DELETE CASCADE` orphans are removed, `ON DELETE SET NULL` references are cleared so download history keeps its rows — and prints exactly what it did. It refuses to run without `--yes`.

If your platform can't run a different command, set `BINDERY_DB_FK_CHECK=report` (or `=repair`), start the container once, read the log, and unset it.

## A very old library with no user account upgrades with no owner

If your database is from v0.5.2 or older, or you never created an account, your
books and authors have no owner after the upgrade. Bindery treats them as shared:

- Every account sees them, including accounts you add later.
- With `BINDERY_ENFORCE_TENANCY` on, a `user` can see them but only an admin can
  change them. With it off (the default) nothing changes.
- First run setup creates your admin account as usual. It does not take ownership
  of the existing books, which is different from an upgrade where an account
  already existed.

Releases v1.0.0 to v1.54.1 refuse to upgrade a library from before 1.0 that has
no account, with `025_multiuser.sql pre-flight`. Upgrade to a later release. See
[multi-user.md](multi-user.md) for what shared means.

## A grabbed book never imports

The book shows **grabbed** in History and reaches 100% in your download client, but Bindery never imports it. Usually one of the causes below.

### qBittorrent 5.x with an old Bindery

qBittorrent 5.x changed the reply it sends when a torrent is added: 4.x answered with the plain text `Ok.`, 5.x answers with a JSON object. Bindery **before 1.12.1** only understood `Ok.`, so it treats every add to a qBittorrent 5.x client as failed even though the torrent was accepted and downloads fine.

You may see `add torrent failed: {"added_torrent_ids":...}` or `failed to send to downloader`. Because Bindery believes the hand-off failed, it never records the download, so it is never imported and no `importFailed` event appears.

**Fix:** upgrade to Bindery **1.12.1 or later** (the current release is recommended). Bindery 1.11.0 and earlier cannot complete torrent grabs against qBittorrent 5.x at all — it is a hard incompatibility. After upgrading, re-grab anything that was stuck.

### rdt-client says finished but Bindery keeps downloading

rdt-client (used as a qBittorrent client) can report a finished torrent as `pausedUP` at 100% while still saying bytes are left, reported with AllDebrid. Bindery 1.54.1 and earlier waited for the bytes left to reach zero, so the import never ran, and the Queue item failed once the torrent was removed from rdt-client. Upgrade: a `pausedUP` or `stoppedUP` torrent at 100% now imports. The debug log line `qbittorrent: torrent status` shows `qbit_state`, `progress` and `amount_left`.

### "Incomplete download: audio files are not on this host"

The torrent client calls the download complete, but some of the audio files it lists are not where Bindery looks, or are symlinks, which Bindery does not import. Nothing is imported, so you never get part of a book marked as imported. Bindery waits without spending import retries and imports once every file is there. After about 30 minutes with no change it blocks the download.

- Finish the download in the client. With rdt-client, check the host download action: **Download none** marks a torrent complete without fetching anything.
- Check PathRemap if only some folders are visible to Bindery.
- Files you deselected in the client (priority "do not download") are not waited for. rdt-client with AllDebrid reports that priority for every file, so there all audio files are expected.
- To take only what you have, or if you removed or renamed tracks on purpose, use manual import.
- If an audiobook import in **move** mode stopped partway, the other tracks are already in the library folder. Move them together, or manual import the rest.

Ebook files are not checked this way: several ebook files in one download are alternative formats.

### The file is in a language your profile does not allow

The Queue row is **importBlocked** with a message like `file declares Swedish (swe), but the metadata profile "Standard" allows only English (eng)`. The release name did not say its language, so it passed the search filter, but the ebook inside (an EPUB, or a MOBI, AZW or AZW3 Kindle file) declares one the author's metadata profile does not allow. Bindery placed nothing, added the release to the Blocklist and left the book Wanted, so the next search picks a different release on its own. See [the file's language is checked at import](User-Guide-Wiki.md#from-wanted-to-your-library) for the full rule.

If the file is what you want after all, press **Match to book** on the row and pick the book, or import it through **Import → From a folder**; a manual import is never refused for its language. To accept more languages for this author from now on, add them to the metadata profile, or set it to any language. Releases already blocklisted for this stay there until you remove them in **Settings → Blocklist**.

### A foreign language audiobook was grabbed by an English profile

Bindery also checks the language tag of the audiobook files at import and refuses a release whose tagged language is not allowed, so a release whose name says nothing is caught when the files arrive. A file with no language tag is never refused. If a tag is simply wrong, use **Match to book** on the Queue row to import it anyway.

Scene audiobook names carry their language only as a short code, and the search filter reads those codes. It reads a code in the suffix after a marker (`audiobook`, `abook`, `mp3`, `m4b`, `flac`, `aac`, or a disc token such as `4CD` or `2MP3CD`), as in `-AUDIOBOOK-WEB-DE-2023-GROUP`, and a capitalised two or three letter code placed just before a marker, as in `Author-Title-DE-AUDIOBOOK-4CD-FLAC-2005-GROUP`. The mangled German words `ungekrzt` and `gekrzt` count as German as well. The code never counts from the title.

The rules are deliberately narrow, because an English release dropped by mistake is worse than a foreign one that slips through. "Capitalised" below means the code is all capitals.

- **A code before a marker** is only read in a scene shaped name: capitals joined by single separators to the token before it and to the marker, no spaces from the code to the year, a group after the year, and a lowercase letter somewhere before it (an all caps name tells nothing). Only `IT` and `NO` are excluded there, because they are English words and titles; other codes that are also words can still tag a release, for example `Title-SE-AUDIOBOOK` (Special Edition) reads Swedish, `Title-DE-AUDIOBOOK` (Deluxe Edition) German and `Mr_Mercedes-DK-MP3-2014-GRP` Danish. After a marker `IT` and `NO` still count.
- **A spaced, human written name** counts a capitalised code right before a year, or right before the group when a marker or a year sits directly before the code. `IT`, `NO` and `HI` are refused as words when the year is the last token (`Audiobook - IT 2017`, `Hi 2010`) and when the code sits right before the group (`3CD IT GRP`, `Audiobook 2018 NO GRP`), so a genuine `Audiobook - NO 2019` stays untagged. `read by Robert DE NIRO`, `DE LUXE` after a year or in running text, and `MP3 PT 2` are not read. A code before the group needs a marker or year directly before it, so a true `M4B 64kbps DE GRP` or `MP3 - 320 - DE - GRP` is no longer read. A group that is itself a word still fools it: `Audiobook 2018 DE NIRO` and `Audiobook MP3 DE LUXE` tag German, as they did. Spaced names with a group after the year are read as before, so `(MP3) Stephen King IT 2018 GRP`, `(Audiobook) Dr. NO 2018 GRP`, `Audiobook - IT 2019 - GRP` and `(Audiobook) (DE LUXE)` still tag wrongly, as they did.
- `-WEB-SE-` with no audiobook marker is not read, because `WEB` is not treated as a marker.
- **Two codes:** `-DE-EN-` after a marker is tagged both German and English, so an English only profile drops it. Before a marker only the code next to the marker counts: `Title-DE-EN-AUDIOBOOK` reads English only and `Title-EN-DE-AUDIOBOOK` German only.

Nothing here has been run against live indexers beyond made up names in the tests. If a foreign release still gets through, its name carries no marker this reading accepts. Blocklist that release in **Settings → Blocklist** so the next search picks another.

### Bindery cannot read the completed files

**Start with Diagnose.** In **Settings → Download Clients**, press **Diagnose** on the client. It works out where Bindery's grabs actually land for ebooks and for audiobooks (the save path Bindery sends, the category's folder, or the client default, and it says which), applies the path remap the same way the importer does, checks that Bindery can read and write the result, and tries a hardlink into each library folder. The panel puts the first thing to fix at the top and shows the paths side by side: where the client puts the files, which remap applied, and where Bindery looks. **Copy report** copies the check results and paths without the host, port or username, so it is safe to paste into an issue or Discord.

A few answers need explaining:

* **Outside every folder it is configured to use.** The remapped path is not under `BINDERY_DOWNLOAD_DIR`, `BINDERY_AUDIOBOOK_DOWNLOAD_DIR` or a library folder. Bindery does not look inside such a folder at all. Almost always a missing or wrong path remap.
* **Differs only in letter case.** Linux folder names are case sensitive, so `/Downloads` and `/downloads` are different folders. Fix the case in the remap.
* **SABnzbd did not share its folder settings.** SABnzbd only gives its folders to the full API key. With the NZB key the folder rows stay unknown; that is not a failure.
* **Did not respond within 10 seconds.** A stat on that folder hung, which is what a network mount that has stopped answering does. Check the mount; the request gives up rather than waiting.
* **Client reaching indexers: unknown.** This row is always unknown. Bindery fetches NZB and torrent files itself, but it cannot test the client's own network, VPN or DNS.

If Bindery and the download client see the storage at different paths (different container mounts), Bindery cannot find the finished download. This usually surfaces as `importFailed` in the Queue with *nothing at `<path>` on this host*.

That message lists three causes, because all three produce the same missing path and only you can tell them apart:

1. **The download hasn't finished.** With qBittorrent's temp/incomplete directory enabled (`Session\TempPathEnabled=true`), the final save path doesn't exist until qBittorrent finishes and moves the payload there. Nothing to do — Bindery imports it when it lands.
2. **The files moved or were deleted since.** Common after deleting a book (or its files) from the UI while the torrent stays in the client, and after an import in `move` mode. Re-download, or point the client back at the files.
3. **Bindery and the client see different filesystem roots.** This is the path-remap case: set a download-client path remap in **Settings → Download Clients**, then use **Queue → Retry import**. See [Path remapping](./DEPLOYMENT.md#path-remapping-multi-container--multi-pod-setups) in `DEPLOYMENT.md`.

**Download client on Windows, Bindery on Linux or Docker?** The client reports a drive path like `S:\Downloads`, which can never exist inside Bindery, so a remap is mandatory. Write the pair with the drive letter on the left: `S:\Downloads:/mnt/Storage/Downloads`. The colon after the drive letter is part of the path, not a second separator. Bindery **1.32.1 and earlier** read that same string as `S` mapping to `\Downloads:/mnt/Storage/Downloads`, so the remap silently did nothing: torrents were added, author and book folders were created, and no file was ever copied. If the Test button warns about the path on one of those versions, upgrade; no spelling of the pair works there. See [Windows download client, Bindery on Linux](./DEPLOYMENT.md#windows-download-client-bindery-on-linux-or-docker) in `DEPLOYMENT.md`.

Bindery does not spend import retry attempts while there is nothing at the path, so a download in this state keeps its full retry budget for attempts that could actually work — it stays `importFailed` with the reason visible, and imports on its own as soon as the files appear.

If the files never appear, it does not wait forever: after about 30 minutes of finding nothing (120 poll cycles) the download flips to `importBlocked` with a message naming the path it checked. From there you can **Retry import** once you've fixed the path, or grab the release again from search — a blocked entry no longer blocks a re-grab.

**Stuck at `grabbed` rather than `importFailed`?** On Bindery 1.35.x and earlier, a qBittorrent download the client called complete while sending no content path sat at `grabbed` forever, with the log repeating *will retry next cycle*. Upgrade: from 1.36.0 that case fails the import with the missing path message above, retries if the files turn up, and blocks once they never do.

### "Waiting for … to be extracted"

The download's folder holds an archive (`Title.part1.rar`, or `Title.rar` and `Title.r00`…, a `.7z`, or a `.zip`) and no book file yet. Bindery waits, without spending import retries, for the files to be extracted into the download's folder, and imports them as soon as they appear. If nothing extracts it within about 30 minutes, the download is blocked with *this download holds only an archive*. The message names the archive and its type.

- **RAR and 7z** are never unpacked by Bindery. Usenet clients unpack them before they report a job complete. For torrents, or a client that does not, set up an unpacker as described in [Storage and Hardlinks, RAR-packed torrent releases](Storage-And-Hardlinks-Wiki.md#rar-packed-torrent-releases), such as unpackerr, or extract the archive into the folder yourself, then use **Retry import**.
- **ZIP** is the container SABnzbd and NZBGet leave alone, and scene ebook releases, German ones especially, are often a zip that holds a rar that holds the EPUB. Bindery unpacks the zip itself, with no external tool, when the setting **Extract ZIP archives of usenet downloads** (`import.extract_zip`, Settings, File Naming) is on. It is **off by default**: a zip is an archive from the internet, so you opt in. While it is off, the Queue says the download is waiting for the zip to be extracted and that extraction is switched off. It extracts one level: a zip that comes out of a zip is left alone, and so is a RAR that comes out of it, which then waits for an unpacker as above. The zip stays in the folder with a small marker file (`.bindery-extracted-zip`) that stops a retry from opening anything again. In copy mode nothing in the folder is removed afterwards: the zip, the extracted files and the marker stay with the download client's job, as the other files of a job do. Hardlink mode behaves like move mode for a usenet job (Bindery moves usenet files rather than hardlinking them), and in both, once every book file has imported, the job folder is removed as before, and the zip and the marker go with it, unless the zip held a file the cleanup does not recognise as a release extra (an `.exe`, say), which keeps the folder.

Bindery extracts a ZIP only when all of this holds, and otherwise says why in the Queue message and leaves the folder as it was:

- the download came from SABnzbd or NZBGet, never a torrent or a Soulseek folder, and the import is not a manual one;
- the folder sits inside `BINDERY_DOWNLOAD_DIR`, `BINDERY_AUDIOBOOK_DOWNLOAD_DIR`, or the Bindery side of the client's path remap (or `BINDERY_DOWNLOAD_PATH_REMAP`), after symlinks are resolved. A path the client reports outside those folders is never written to, and neither is the download folder itself;
- the folder holds no book file yet, and the zip is directly in it.

Limits, checked before anything is written and again while copying: at most 20 zips in a folder, 2000 entries in all of them, a central directory of at most about 2.6 MB (Bindery reads no more than that of it, whatever size the archive declares, as the directory is held in memory whole), 4 GiB unpacked in total, 2 GiB for one file, and a compression ratio of at most 100 to 1, so a zip bomb is refused. Before the first write Bindery also checks that the folder's disk has room for everything the zip declares, plus a 64 MiB margin, and writes nothing if it does not (not measured on Windows). An entry name is at most 1024 bytes, 255 bytes per path segment and 32 levels deep, and all the zips together may create at most 2000 folders; one entry over any of these refuses the whole archive. An entry whose name is absolute, contains `..` or a drive letter (a backslash counts as a separator) refuses the whole archive too. Password protected entries, links and special files are skipped, and the message says how many. A file that is already in the folder is never overwritten. A failed extraction removes what it wrote. Files are created with the permissions your umask or the folder's default ACL give them, never with an archive's own mode bits (no setuid, no execute), and folders follow `BINDERY_DIR_MODE`, like the library folders.

The extraction stops after 10 minutes in all, or when Bindery shuts down, removes what it wrote, and the Queue says so. It also refuses to treat a folder as a download folder when it is `/`, your home, or equals or contains a library folder or root folder, so a path remap to `/data` that also holds your library does not switch the guard off. If the job folder is swapped for a link while Bindery is opening it, nothing is written.

What happens with awkward archives, all of it skipping and never overwriting:

- **A colon in a name** (`Dune: Messiah.epub`, `book.epub:Zone.Identifier`) becomes an underscore, so no book is lost. A leading drive path (`C:/x`) still refuses the archive.
- **An entry named `.bindery-extracted-zip` (any case, any folder)**, or on a Windows host a device name (`CON`, `nul.txt`) or a name ending in a dot or space, is skipped. The rest of the archive extracts, the Queue message names the first few skipped entries, the marker file lists them, and in move mode the job folder and the zip are kept so the skipped entry is not deleted. On Linux and macOS those Windows names are ordinary and extracted. Extraction on Windows is unverified.

- **Two entries with the same name:** the first copy is kept, the second is skipped.
- **A directory entry, then a file of the same name:** the file is skipped and the empty directory stays.
- **`A.txt` and `a.txt`:** on Linux both are written, as they are two names there.
- **A name that is not valid UTF-8** (an older zip with a CP437 umlaut), or that holds a control character: each bad byte run or control character is written as an underscore.
- **A zip that holds nothing that looks like a book** (an `.exe` and a notes file, say): the extraction is undone, the Queue says Bindery extracted it and found no book, and the marker stays so a retry does not repeat it. A tiny notes file beside the zip does not stop the extraction; a real book file does.

If a zip is refused, extract it yourself, then use **Retry import**. To turn the feature off, untick the setting; the download then waits for an unpacker, as a RAR does.

### "No book files in this torrent"

The download client's file list for the torrent names no book or audio file, usually because the release is packed as an archive. When the download's folder is the client's save path, shared with other downloads, Bindery imports only the files the client lists, so it blocks the download rather than look through that folder for a book. That is always the case for Transmission and for a qBittorrent torrent added without a root folder. A book an unpacker extracts beside the archive is not in that list either, so it is not imported on its own. Extract the book and import it with manual import, or grab another release. Before this check, such a torrent could be imported with another download's book from the shared folder.

### "Already grabbed" when re-grabbing a release

Clicking **Grab** on a release you already have a Queue entry for is refused with *already grabbed*, and the message now names the state that entry is in.

- **`importFailed`** — the scanner is still working on that download. Use **Queue → Retry import** to re-run the import against the files it already has, or remove the Queue entry if you want to grab the release fresh. If its files are simply not there, it turns into `importBlocked` (see above) and becomes re-grabbable on its own.
- **`imported`**: you already have it. If that import left nothing usable, Bindery asks whether to **Grab anyway** (on the Search page, a book's search results and the Wanted page). Confirming reuses the old Queue entry and sends the release to your download client again. Nothing is removed from the client, and the grab does not touch the files the book already has. Use it only when the earlier files are missing: while they still exist, the importer's duplicate checks skip the new download, so it cannot replace them or give you a second copy. Over the API, send the same grab again with `"force": true`; the refusal says whether that is allowed with `"forceAvailable": true`, which is only ever set for your own imported release, never for one still downloading or importing. If you have since deleted that book (or its author), the release is no longer held at all: grabbing it again goes through without asking and reuses the old Queue entry, and automatic search will pick it too once you add the book back. Either way, usually you can leave your download client as it is; the two exceptions are under the table. What happens next depends on the client:

  | Client | If it still has the release |
  |---|---|
  | qBittorrent, Transmission, Deluge, rTorrent | Bindery picks up the torrent the client already holds and imports its files, as long as they are still in the client's download folder. Nothing downloads again. |
  | SABnzbd, NZBGet | The release downloads again. Bindery adds NZBGet jobs past its duplicate check, and SABnzbd's duplicate detection is off unless you turned it on, in which case SABnzbd may hold or refuse the job. |

  If you removed the torrent from the client, it downloads again like any new grab. In two cases you need to do exactly that: remove the torrent from the client first, then grab again.

  - **Import mode `move`.** The earlier import moved the files out of the client's folder, so the torrent Bindery picks up has nothing left to import. The Queue entry never imports, and every later grab picks up the same empty torrent.
  - **qBittorrent 5.1 or older.** Bindery recognises a torrent qBittorrent already holds from its `409 Conflict` reply, which qBittorrent sends from 5.2 on. Older versions answer with a plain `Fails.`, the same reply as any other refused add, so the grab fails.
- **downloading / grabbed / importing** — it's in flight; check the Queue.
- **`importBlocked`** — a re-grab is allowed and reuses the existing Queue row with a fresh retry budget. Use this when the original files are gone; use **Retry import** instead when they're still on disk.

### Automatic search skips a release you have a failed Queue row for

Automatic search applies a narrower rule than the Grab button. A Queue row stops the sweep from grabbing that release again when it is in flight, when it is imported into a book you still have, or when it is `importBlocked`. A `failed` row does not: six hours after it failed, the next sweep grabs the release again and reuses the same Queue row, with the old error message, import path and client id cleared.

The six hour wait counts from the failure itself, not from when the download was added or started. A torrent grabbed at noon that your client gives up on at ten in the evening is retried from ten in the evening. The wait is there because a release that fails at the download client often fails again the moment it is re-sent, so without the wait a bad release would be re-grabbed on every sweep. Clicking **Grab**, or **Retry download** on the row (below), has no wait and retries straight away.

When the download client says the release itself is broken, Bindery does not wait at all: it adds the release to the Blocklist, and the next search picks a different one. The Blocklist entry's reason names the client's verdict, for example `downloadFailed: FAILURE/PAR`. That covers these failures:

| Client | Blocklisted |
|---|---|
| NZBGet | `FAILURE/PAR`, `FAILURE/UNPACK`, `FAILURE/HEALTH`, `FAILURE/SCAN`, and `FAILURE/BAD` (marked bad by you or by a script) |
| SABnzbd | Missing articles (*Aborted, cannot be completed*, *Not on your server(s)*, *Download might fail*), a failed repair, an unpack that failed with a CRC error, a missing volume or a password, a corrupt or unusable RAR, failed verification, and a job aborted for encryption or an unwanted extension |

Nothing else is blocklisted on the first failure. SABnzbd's messages are matched in English; with SABnzbd set to another language none of them matches, and its failures are only retried. Remove an entry under **Settings → Blocklist** to let that release be grabbed again.

Some releases fail every time with a message that does not name them. These, and only these, are counted per release: SABnzbd's *Post-processing was aborted*, *Unpacking failed, see logfile* and *Repairing failed, ...* (unless it mentions an errno, a disk, space or permissions), and NZBGet's `FAILURE/INTERNAL_ERROR`. The release is blocklisted after three such failures, at least an hour apart and spanning at least 24 hours, inside seven days, and only while the client is otherwise working:

- no other release failed on that client in the last 24 hours (a broken release the rules above blocklist, a failed NZB fetch, a duplicate and a deleted job do not count here);
- the client completed another job of the same media type (ebook or audiobook) since this release's last counted failure (for the first one, in the last 24 hours). **A client that completes nothing of that type for a while will not blocklist**, and the release is retried every six hours as before.

At most one release is blocklisted this way per book and media type until that book imports that type through a download again. Removing the entry does not add it back, and a second bad release of the same book is not blocklisted automatically; use the Blocklist action on its History entry. A download that is not linked to a book is never blocklisted this way. The reason reads `downloadFailed: the download client could not process the release, failed 3 times in a row`. A client fault that only some jobs hit can still get one release blocklisted; remove the entry once the client is fixed. Two releases that keep failing side by side stop each other from counting.

NZBGet does not keep its own problems apart from the release's. A missing or misconfigured unrar or 7z, a full disk while unpacking, a folder it cannot write, or a par2 memory error also end as `FAILURE/UNPACK`, `FAILURE/PAR` or `FAILURE/SCAN`, and then every job fails, not just one. `FAILURE/HEALTH` and `FAILURE/BAD` have no such cause, so they are always blocklisted. For the other three Bindery looks for evidence before it blocklists:

1. **The job's log in NZBGet.** A CRC error, a missing volume, too little repair data, or a par check skipped for poor health means the release is broken, and it is blocklisted. A line such as `Unrar: Could not start /usr/bin/unrar` (a post processing script that will not start does not count), `Unrar error code: 8`, `Could not move file` or a par2 `out of memory` means the problem is on NZBGet's side: the release is not blocklisted, and that step stops being blocklisted for the client until NZBGet completes it again. This needs NZBGet's per job log, which is on by default (`NzbLog=yes`).
2. **NZBGet's own tool check** (NZBGet 24 and later). When an unpack failure has nothing in its log, and when you add, save or test the client, Bindery asks NZBGet whether it can find UnRAR and 7-Zip, and reuses the answer for six hours (the check is not free: NZBGet runs the tools and looks up its public address to answer it). If UnRAR is missing, the client shows an error saying so, and unpack failures are not blocklisted until it is found. A missing 7-Zip on its own is only logged, since NZBGet's default 7-Zip setting is often not installed and RAR releases do not need it.
3. **A count, when the log says nothing.** When three different releases from one client fail the same step within two hours and none completes that step in between, Bindery stops blocklisting that step for that client.

Each of these is per step: a paused unpack step never stops `FAILURE/HEALTH` or `FAILURE/PAR` from being blocklisted. While a step is paused, the client shows a warning under **Settings → Download Clients**, the log has a `WARN` line, and its failed downloads are retried after six hours as usual. It resumes when NZBGet completes that step again (a download that NZBGet actually unpacked, for the unpack step; a completed plain epub does not count), or when you save or disable the client. When it was the count that paused it, the first two releases are already on the Blocklist; remove them there if NZBGet was at fault.

SABnzbd needs none of this: it refuses to start downloading without unrar, skips 7-Zip archives when 7-Zip is missing, and reports a full disk or a failed move with its own messages, so its content failures are always blocklisted.

#### Torrents that keep failing

Torrent failures are the other half of the same loop, and Bindery is deliberately cautious with them: a Blocklist entry never expires and applies to every user, and most torrent failures are the indexer's or your own setup's fault, not the release's. So a torrent is blocklisted automatically only when the same release has failed three times in a row with evidence that points at the release, and every doubt resolves towards not blocklisting. This section applies to torrents only; usenet releases follow the rules above.

What counts, and what does not:

| Failure | Effect |
|---|---|
| The indexer answered the download link with 404 or 410 (the link is gone) | Counts, but only while the indexer is otherwise serving (see below). |
| The indexer answered the download link with a 500, 502, 503, 504 or 520 to 527 and no "disabled till" notice or Retry-After (Prowlarr's 500 `Download failed`) | Counts under the same conditions, and the first and last counted failure must also be at least 24 hours apart, so a flapping tracker is not held against a release inside a day. Prowlarr answers a rate limit or a ban with 429 and a failed fetch of that release with 500, so a 500 on one release while the indexer serves others points at the release. Each one also pauses the indexer, as below, so a single 5xx only ever backs off. A flapping tracker can look the same as a bad release: if a good release was blocklisted this way, remove its entry under **Settings, Blocklist**. |
| The indexer answered with a 5xx that carries a Retry-After, or with 501, 505 or 511 | Never counts. A Retry-After is the tracker rate limiting or in maintenance, the same as a 429. The indexer is paused until the time given. |
| The grab was sent but no poll ever found the torrent in the client | Counts under the same conditions. A single occurrence is usually a client restart and is retried as before. Bindery cannot tell why the client never listed it: a Bindery side fault (an unsigned indexer URL, a dropped add) and a client that was down both look the same. The Queue message reads `never reached the download client`. |
| The client listed the torrent at some point and later no longer has it | Recorded as `clientRemoved`, never counts. This is you removing it in the client, the client dropping it, or a wiped client. The row is failed and the book is searched again as before. The Queue message reads `removed from the download client`. Downloads that were already running when you upgraded to this version are treated this way too, so an upgrade cannot make an old download count. |
| The indexer answered the link with HTTP 429 or a "disabled till" notice | Never counts. A daily quota and a dead link look the same from here. The indexer is paused instead: until the time it gave (capped at 24 hours, at least 5 minutes), otherwise one hour. Its releases are skipped, the search tries the next one, and the search outcome reads `indexer backing off until ...`. The pause is held in memory, so a restart forgets it. |
| qBittorrent or Deluge reports the torrent as errored | Recorded in History, never counts. qBittorrent's error state is usually a full disk or an unwritable save path, which would otherwise blocklist every release in turn. The Queue message says so. |
| The client is unreachable, a timeout, a rejected credential, or an HTTP error from the client itself | Never counts. Retried after the six hour wait. |

"Three in a row" means three counted failures at least an hour apart, inside seven days, with no import of the release and no send that went through without failing in between. The failures must also be evidence about the release rather than the indexer: a failure does not count when another release from the same indexer failed in the last 24 hours, when the indexer sent no other release to your client since this one last failed, or when the download has no indexer. When several releases of one indexer answer 404 or 410 together, that indexer is paused as well. The entry is release scoped, so like the usenet entries it blocks the release for every book and every user. Its reason names the failure and the count, for example `downloadFailed: the indexer no longer serves the release (HTTP 404), failed 3 times in a row`, and History shows each failure with the same wording. Nothing from the error text, such as a URL with an API key, is copied into History or the Blocklist.

What this does not do, so you are not surprised:

- An indexer that fails every release (a 500 on all of them, or a banned account) is only paused, never held against a release, because each release's failure makes the others indexer wide, and a release that fails every cycle on an indexer that serves nothing else never reaches three. A release that is dead for good on a quiet indexer, and two dead releases of one book on the same indexer, can therefore be retried every six hours for ever.
- A once a day quota that rejects the last release of an otherwise healthy indexer is treated as the indexer's problem and is never blocklisted.
- **Removing a torrent in your client is safe.** Bindery records the first time a poll finds a download in the client. A release you cancel there, however often, is only ever retried, never blocklisted. The limit is a torrent you remove within about ten minutes of the grab, before a poll has listed it: that looks like one that never arrived.
- **A fault on Bindery's side can leave failures behind.** If an earlier Bindery version or setting problem (an unsigned indexer URL, a dropped add) made a release never arrive once or twice, those failures stay in the seven day window and the next one can be the third. Fix the cause and remove the Blocklist entry if a good release is caught; Bindery does not reset the count when it is upgraded.
- **A release that fails alone keeps its neighbours from counting.** Failures that were not counted still count as "other releases failed" for the indexer, so a dead release alone on a quiet indexer, retried every six hours, stops a second release on that indexer from counting for 24 hours after each attempt.
- The Grab button is not paused and does not count: a manual grab always goes through.

For those cases, blocklist the release by hand. On the History page, the `downloadFailed` entry for the release has a Blocklist action. The release then stays out of every future search until you remove its entry on the Blocklist page.

In short, only three torrent failures can blocklist a release on their own: a 404 or 410 on the link, an origin 5xx on the link without a "disabled till" notice or Retry-After (over at least 24 hours), and a grab the client never listed. To undo an automatic entry, open **Settings → Blocklist**, find the release (its reason starts with `downloadFailed:`) and remove it; the next search can pick it again.

`importBlocked` is deliberately left to you. Those files downloaded fine and are still on disk; what failed was the import. The sweep cannot tell whether they are still there, and re-downloading them would fetch bytes you already have and leave the old torrent in your client with nothing tracking it, so a blocked row is only ever re-grabbed when you ask for it. Use **Retry import** if the files are still in place, and **Grab** if they are gone.

Earlier releases let a failed row block the release permanently, and the skip was silent: the log showed `auto-grabbing book` and then nothing, as though the grab had gone ahead. Every skip now writes a line naming the release, its GUID, the blocking Queue row and its status, and the `book search finished` line for that book ends with an `outcome` that says the same thing.

### Retrying a download that failed

A Queue row in `failed` never produced a file: the grab did not reach the download client, or the client gave up on it. There is nothing to import, so **Retry import** does not apply and is not offered. Use **Retry download** on the row instead. It sends the same release to your download client again, which is the right move when the cause was transient (the client was down, the indexer answered 429 or 500). It deliberately does not search for a different release; when the release itself is gone, search the book and grab another one, or blocklist this one first. A release NZBGet or SABnzbd failed as broken is already on the Blocklist (see above), so a search moves past it on its own; **Retry download** still sends it if you ask.

To retry in bulk, tick the rows and use **Retry selected**, or use **Retry all failed** above the list, which covers both stages: an import failure has its import re-armed, a failed download has its release re-sent. Both ask for confirmation when a re-send is in the batch, because that hands work back to your download client.

### A grab fails with "indexer ... is pinned to download client ..."

The indexer has a **Download client** set in Settings → Indexers, and that client
cannot take the grab. The message says which of three things is wrong: the client
is **disabled** (enable it in Settings → Download Clients), it **no longer
exists** (choose another client on the indexer), or it is the **wrong protocol**
(a torrent client on a usenet indexer, usually because the client's type was
changed after the pin). If the client is enabled but the message says the
release could not be sent, the client is not answering: check that it is running
and reachable from Bindery.

The message names the indexer, and the client too when you are an admin; other
users see the indexer only.

Bindery will not send the release to a different client. That is deliberate: the
pin exists so a private tracker's torrents never reach your public client. To
send the indexer's grabs through the normal routing again, set its **Download
client** back to *Default*. A grab refused before anything was sent creates no
Queue row: from the search page the error appears on the page, and a scheduled
search records it in History (once a day per book and indexer, and as a
notification naming the indexer). Just search or grab again once the cause is
fixed. Only a grab that reached an enabled client and failed there leaves a
failed Queue row with **Retry download**.

Limits worth knowing:

* A scheduled search skips only the failing indexer's releases. Releases from
  other indexers for the same book are still grabbed, and nothing from the
  pinned indexer goes to another client.
* Which indexer a grab belongs to is decided from the `indexerId` sent and the
  release URL's host: a pinned `indexerId` always wins; an unpinned one is taken
  at face value if its host matches the URL (and refused if it contradicts the
  URL's host while a pinned indexer owns that host); an unknown or missing id is
  treated as no id, and then the indexers on the URL's host decide (none:
  unpinned, one: that indexer, several with one pinned: refused). Grabs from the
  Bindery UI and the scheduler always send the indexer.
* An id-less API grab can only be tied to a pinned indexer by host. The match
  ignores case, a trailing dot and the port, so `prowlarr` against
  `prowlarr:9696` works. It does not match aliases of one machine (`localhost`,
  `127.0.0.1` and a DNS name), `www.` or other subdomains, scheme-less indexer
  URLs or punycode spellings; such a grab is routed as if unpinned. Send
  `indexerId` to be sure the pin applies.
* On a shared Prowlarr or Jackett host, one pinned indexer makes id-less API
  grabs fail for every other indexer on that host, because such a grab cannot be
  told apart. Send `indexerId` (the UI and the scheduler already do).
* A pending (held) release from a pinned indexer whose client is down stays in
  Pending and is tried again on the next sweep. It is not discarded.

### The Queue looks empty, or shorter than it should be

Look for a banner above the list saying *Could not reach `<client>`. This list may be incomplete*. Bindery gives each download client a short deadline when it renders the Queue, and a client that misses it is dropped from that render, so its rows are missing until the next poll succeeds. The rows and the downloads themselves are fine. Check the client is up and reachable at the host and port in **Settings → Download Clients** (its **Test** button is the quickest answer), and remember a client that is up but very slow to answer will do this intermittently.

### "Could not match any book to this download"

The files downloaded fine, but Bindery couldn't tie them to a book in your library, so the item sits in the Queue as `importFailed` with *could not match any book to this download*. This happens when a release was grabbed without a specific book (e.g. from the free-text Search page) or its title didn't parse to a catalogue book.

For a download grabbed without a book, Bindery tries, in order: the title and author embedded in an EPUB or a Kindle file (MOBI, AZW, AZW3), the file name, and the release title you grabbed. A file name is used only when it names the book exactly or its author agrees, and the track files of a multi-file audiobook (`01. Track 1.mp3`) are skipped, since their names are not titles. When none of these is certain, the item waits for you rather than guessing. If an item was imported under the wrong book, use **Fix match** on that book's page; if it is still in the queue, import its folder from **Import** and pick the right book there.

**Fix:** on the failed Queue item, click **Match to book**, search your library for the correct book, and select it — Bindery imports the already-downloaded files against it and the item flips to **Imported**. If the book isn't in your library yet, add it first with **Books → Add Book** (pick the book row, or its author's row to bring the whole catalogue in), then match. Once matched, an item shows **Matched to *&lt;book&gt;*** and its **Retry import** button re-runs the import against that book.

If the item was left unmatched long enough for the scanner to retry it a few times, it turns into `importBlocked` with *import retry limit reached*. That's the same situation — the files are still there — so **Match to book** and **Retry import** work exactly the same on a blocked item; matching it re-imports the recorded files, and Retry import re-arms the scanner with a fresh retry budget.

### qBittorrent files land in the download root instead of the category folder

The torrent shows the right **category** label in qBittorrent, but the files are written to the download root (e.g. `/data/downloads`) instead of the category's configured save path (e.g. `/data/downloads/torrents/audiobooks`). The poller can't find them there and the import never starts.

This happened on Bindery **1.22.1 and earlier**: Bindery sent the category **and** an explicit save path with automatic torrent management (auto_tmm) off. With auto_tmm off, an explicit save path overrides the category's save path, so qBittorrent dropped the files in the root.

**Fix:** upgrade to the current release. Bindery now enables auto_tmm and omits the explicit save path whenever a category is set, so qBittorrent places files at the category's configured save path (the source of truth for Bindery's health checks). On an older version, work around it by enabling **Automatic Torrent Management** for the category in qBittorrent, or by setting the category's save path to match Bindery's download root.

## A download client tests fine but every poll logs "invalid character '<'"

```
qBittorrent category path check failed: decode categories: invalid character '<' looking for beginning of value
```

The client answered with a web page where Bindery expected JSON. Almost always the **Host** field holds more than a hostname, so every API request lands on the client's own web UI index page instead of its API. That page is served with a perfectly healthy HTTP 200, which is why **Test** used to report the connection verified: something did answer.

The value behind the message above was `192.168.1.50:8080/#/`, copied straight out of a browser address bar. Bindery appended its own port and path to it, so requests went to `http://192.168.1.50:8080/#/:8080/api/v2/...`, and the `#` threw away everything after it (#2203).

**Fix:** open **Settings → Download Clients**, edit the client, and leave a bare hostname or IP in Host. The port belongs in **Port**, a reverse proxy prefix belongs in **URL Base**, and `https` is the **Use SSL** checkbox. See [What goes in a download client's Host field](./DEPLOYMENT.md#what-goes-in-a-download-clients-host-field) for the full table.

Current releases refuse to save a Host like that, fail **Test** with a message naming the port and path to move, and turn the client's health dot red, so a client carried over from an older version reports the problem the moment you press Test rather than at the next poll.

If Host is already a bare hostname and the message persists, something in front of the client is serving its own page: check that **URL Base** matches the path your reverse proxy serves the client on.

## The job stays in the download client after Bindery imports it

The book imports fine and shows **Imported** in the Queue, but the job is still sitting in SABnzbd's history (or NZBGet's, or still listed in your torrent client). Once Bindery has taken ownership of the files it asks the client to forget the job, and the client is allowed to say no.

Bindery logs that refusal. Look for a `cleanup failed` warning naming the client:

```text
level=WARN msg="cleanup failed" error="SABnzbd rejected history delete: Job not found" clientType=sabnzbd remoteID=SABnzbd_nzo_abc123
```

Versions before this fix (#2192) produced no log line at all, because SABnzbd and NZBGet report a refused action as a normal HTTP 200 response with a failure flag inside it, and Bindery read only the HTTP status. Nothing about the client's behaviour changed, only whether Bindery notices it.

Common reasons a client refuses:

* **The job was already removed**, by hand or by the client's own retention setting. Harmless, and the message usually says so ("Job not found", or an unknown ID).
* **The client restarted between the download finishing and the import**, losing the history slot.
* **The API user has no permission** to modify history or the queue. Check the API key or the RPC username's rights.
* **The client is busy repairing or unpacking** something else and declines the edit. It normally succeeds on the next import.

Nothing else is affected. The import completed and the book is in your library either way, and removing a Queue item in Bindery still removes Bindery's own row even when the client refuses to drop its copy. If the warning repeats for every import, the job is genuinely piling up on the client side and the reason in the message is what to fix.

## Grab fails with "not allowed to download NZBs" (newznab error 203) on a Prowlarr-synced indexer

Searching works and the same release downloads fine from inside Prowlarr, but grabbing it in Bindery fails with something like:

```
fetch nzb: indexer refused the download (HTTP 400, newznab error 203:
This application is not allowed to download NZBs from NZBFinder.)
```

Some indexers (NZBFinder is the known case) restrict API access to a whitelist of approved applications, keyed on the client's identity rather than your API key. Prowlarr is on that list; Bindery is not yet. Prowlarr answers Bindery's grab with a redirect straight to the indexer (its per-indexer **Redirect** setting), so the indexer sees Bindery's own identity and rejects the download with error 203. The error message names both hosts when this hand-off happened.

There is **no user-side workaround**:

- Disabling Redirect in Prowlarr is not possible for Usenet indexers — Prowlarr requires it and no longer proxies NZB downloads itself (earlier versions of this page and of Bindery's error text suggested that setting; that advice was wrong, see #1424).
- Adding the indexer to Bindery directly doesn't help either: the whitelist covers the whole newznab API, so searches fail with the same error 203 even with a valid API key (#1404).
- Bindery always identifies itself honestly as `bindery/<version>` and will not impersonate Prowlarr or an arr to get around a whitelist.

**Fix:** the indexer has to add Bindery to its approved applications. NZBFinder has been asked and has not approved Bindery (#1425, closed as not planned), so use another indexer for grabs. For other whitelisting indexers, point them at Bindery's stable User-Agent (`bindery/<version>`) and the request pattern (standard newznab caps/search/download on the user's own API key, same as Readarr).

## Grab fails with "SABnzbd rejected download" and the book goes back to Wanted

The grab fails immediately and the book returns to **Wanted**. On Bindery **1.32.0 and earlier** the error named the download client:

```
SABnzbd rejected download
```

while SABnzbd's own log — on the far side of the integration — said the file it was handed wasn't XML at all:

```
Invalid NZB file <release>.nzb, skipping (error: syntax error: line 4, column 0)
```

SABnzbd is right and it is not the culprit. Bindery fetches the NZB from the indexer itself and hands the download client the bytes, so what the client rejected is a response the **indexer** got wrong. Indexers land here by answering a refused, expired or rate-limited grab with an error page under HTTP 200 instead of a 4xx — a 4xx would have been reported against the indexer all along.

The same shape reaches NZBGet; both usenet clients share the fetch path.

**Fix:** upgrade to the current release. Bindery now checks that the fetched body is an NZB before the download client sees it, and reports what actually arrived:

```
fetch nzb: the indexer returned HTTP 200 with a body that is not an NZB:
You have reached your download limit for today.
```

Then act on the snippet — a spent download quota or an expired grab token is the common case, so wait it out or grab from another indexer; an HTML login or challenge page means the indexer session or API key needs attention. On an older release there is nothing to read: SABnzbd purges an invalid NZB before its own backup step, so the bytes are gone by the time you look.

## Deluge's connection test passes but every grab fails

**Test connection** in Settings → Download Clients reports success, and
Deluge's own log shows Bindery's request arriving at the Web UI JSON API:

```
json-request: {"method": "core.add_torrent_magnet", ...}
```

but no torrent is ever added, and the book goes back to **Wanted**. The same
magnet added by hand in the Deluge Web UI works fine.

Deluge runs as two processes. `deluge-web` serves the Web UI and its JSON API;
`deluged` is the daemon that holds the torrents. Logging in authenticates
against `deluge-web` alone, and a Web UI session has to be attached to a daemon
before the Web UI has anywhere to send a `core.` method. Where `deluge-web`
auto connects to a single local daemon on startup this step is invisible. Where
it does not, or where the **Connection Manager** holds more than one host, login
keeps succeeding while every `core.` call fails, which is exactly the pairing of
a passing test and failing grabs (#2204).

**Fix:** upgrade. Bindery now attaches the session to a daemon after logging in,
and the connection test fails with the reason when it cannot, rather than
reporting success.

Two cases still need you, and the error message names which one you are in:

- **No daemon host configured.** Open the Deluge Web UI, add your `deluged`
  under **Connection Manager**, and connect to it.
- **More than one host configured.** Bindery will not guess which daemon you
  meant, because picking the wrong one files downloads somewhere the importer
  never looks. Connect to the one you want in the Web UI and tick its **auto
  connect** box so the session comes back attached on its own.

## Ebook searches on Prowlarr-synced indexers return zero results

Audiobook searches work, indexer tests pass, and running the same query inside Prowlarr returns releases, but every ebook search in Bindery finds nothing. Open **Settings → Indexers** and look at the synced indexer's **Categories**: if it lists `7030` (Books/Comics) and no `7020` (Books/EBook), this is the cause. Every ebook query goes out as `cat=7030`, which is where comics live, not ebooks.

Prowlarr's indexer API does not report a per-indexer category list, so Bindery derives one from the **Sync Categories** of the applications registered in Prowlarr. In 1.32.1 and earlier, any application whose sync categories fell in the Newznab book (7xxx) or audio (3xxx) ranges counted, which meant **Mylar** contributed its comics category `7030` and **Lidarr** contributed the music 3xxx range. A Mylar-shaped scope is the damaging one: it leaves the ebook category list non-empty but wrong, which suppresses both the fallback to the indexer's own capabilities and the search-time `7020` default.

**Fix:** upgrade. Bindery now takes application scopes only from Readarr and LazyLibrarian, the two Prowlarr applications that actually sync books. With neither registered, the indexer's own advertised book and audio categories are used, minus the standard ones that never hold books (3010, 3020, 3040, 3050 and 3060 music, 7010 magazines, 7030 comics). Localised book categories such as 7120 still come through. Bindery also logs a WARN at sync time when an indexer advertises an ebook category that no registered application syncs.

On an older version, the workaround is the per-indexer **Include broad parent categories** toggle, which widens the ebook query to `7000,7030` and does return the 7020 releases at the cost of a broader audiobook query. Editing the indexer's categories by hand does not survive the next sync, which rewrites them.

## "Could not reach the metadata provider" / OpenLibrary timeout

```
metadata provider unavailable: search authors: Get "https://openlibrary.org/..."
context deadline exceeded (Client.Timeout exceeded while awaiting headers)
```

Bindery waited 15 seconds for OpenLibrary (run by the Internet Archive) and got nothing back. Common causes:

- **VPN or datacenter IP** — the Internet Archive throttles or blocks many shared VPN and hosting IP ranges.
- **OpenLibrary outage** — the Internet Archive has intermittent downtime.

Bindery's primary metadata provider is OpenLibrary, DNB (the German national library), Nasjonalbiblioteket (the National Library of Norway), the Bibliothèque nationale de France, the Biblioteca Nacional de España, or Hardcover. If OpenLibrary is unreachable for you long-term, switching the primary provider to Hardcover (`Settings → Metadata Profiles → Library Defaults`, requires a Hardcover API token) is a working English-language alternative; otherwise the fix is to make OpenLibrary reachable.

**Fixes:**

- Behind a VPN: split-tunnel `openlibrary.org` out of the VPN. Metadata lookups do not need VPN protection — only torrent traffic does — so a paid dedicated IP is not required. Switching to a different VPN exit location also often helps, since some exit IPs are blocked and others are not.
- Not on a VPN: retry later, and check the status of `openlibrary.org` / `archive.org`.

## A book is on hardcover.app but doesn't show up in the Add to library search

Hardcover does not have to be the primary provider for its titles to show up: it always runs as a **search enricher** too. The Add to library dialog (behind both **Add Author** and **Add Book**) fans the query out to the primary provider **plus** Hardcover (and Google Books, if an API key is set), then merges in any titles the primary didn't return. Books that only exist on hardcover.app are exactly what that path is meant to surface.

The catch is that **Hardcover's GraphQL API requires an API token for every query, including search**: an unauthenticated request returns `{"error":"Unable to verify token"}`. With no token saved, Bindery skips Hardcover before sending anything, so you only see OpenLibrary / DNB results. The dialog says so: when a search comes back with fewer than five rows, a line under the results reads "Hardcover was not searched: no API token is set", and an admin also sees where to fix it (Settings, API Keys). Startup logs it as well: `hardcover enrichment idle: no api token configured` after the `metadata providers configured` line. Saving a token takes effect on the next lookup, with no restart.

**Fix:** add a Hardcover API token in `Settings → API Keys` (the same token used for [Enhanced Hardcover Series](./Hardcover-Series-Wiki.md) and wishlist features), then re-run the search. Hardcover-only titles should appear in the merged results.

If you want Hardcover to *define* author catalogues rather than only add to them, set it as the primary provider in `Settings → Metadata Profiles → Library Defaults`. The change applies to the next lookup, with no restart. The option stays disabled until a token is saved, and clearing the token is refused while Hardcover is primary, because a tokenless Hardcover primary would fail every lookup. If the token is removed out of band (direct DB edit, restored backup), Bindery logs a warning at startup and falls back to OpenLibrary rather than booting with dead metadata; saving a token again switches the primary back to Hardcover straight away.

If results still don't appear with a token saved, look at the same line under a short result list. It names any provider that did not answer and why: it timed out, it is rate limited, it rejected the API token (admins again get the Settings, API Keys pointer), or it failed some other way. A timeout points at outbound HTTPS access to `api.hardcover.app`; a rejected token means the saved token is invalid or expired (Hardcover answers "Unable to verify token"), and Bindery pauses Hardcover requests until the token is changed. The same line is shown when Google Books refuses its API key: the key is invalid or expired, is restricted so this server may not use it, or its Google Cloud project does not have the Books API enabled. A provider you turned off, and Google Books with no key saved, is not listed at all, because it was never part of the search.

## Hardcover fails with HTTP 500, or the token test shows a Hardcover error page

```
hardcover search books: HTTP 500 (upstream returned a non-JSON response, likely an error page,
so this is a Hardcover-side failure rather than a token problem)
```

This means `api.hardcover.app` answered with something that wasn't JSON, almost always its own HTML error page. It's an outage on Hardcover's side: no token change, reinstall or setting fixes it. Wait for Hardcover to recover, then press **Test** again. Bindery deliberately doesn't print the page it received, because pasting Hardcover's markup into the Settings UI made an upstream outage read like a bad token (#2128).

The error tells you which side failed:

| Message | Meaning | What to do |
|---|---|---|
| `token rejected (HTTP 401: ...)` | Hardcover read the token and refused it | Reissue the token at [Hardcover API settings](https://hardcover.app/account/api) and save it again |
| `HTTP 400: ...` / `HTTP 403: ...` plus text from Hardcover | Hardcover rejected the request and said why | Act on the quoted reason; the token itself is fine |
| `HTTP 5xx (upstream returned a non-JSON response, likely an error page, ...)` | Hardcover served an error page | Nothing on your side. Retry later |
| `HTTP 5xx (upstream returned an empty response body, ...)` | Nothing came back at all | Usually Hardcover, occasionally a proxy in front of your instance. Check `BINDERY_OUTBOUND_PROXY` if you set one |
| `GraphQL: ...` | Hardcover answered normally but rejected the query | A Bindery bug. Please file an issue with the message |

**On token formats:** Hardcover issues `hc_pat_` personal access tokens alongside the older JWTs, and **both work**. Bindery sends whatever you save as `Authorization: Bearer <token>`, which is the scheme Hardcover accepts for either format, so there is nothing to configure per format. Pasting the whole header is fine too: a leading `Bearer ` or `Authorization: ` is stripped before the token is stored. Verified against the live API on 2026-08-24, a made up `hc_pat_...` value comes back as `401 invalid_token`, so a PAT that fails with 401 is a token to reissue, while a PAT that fails with 500 is an outage to wait out.

## A Google Books title says "Author metadata unavailable" when I add it

Google Books gives a volume an author name but no author id, so Add Book normally borrows the author from OpenLibrary, or from an author already in your library with that name. A recent self published book can be on Google Books and nowhere else, so there is no one to borrow from.

When that happens Bindery creates the author itself, with an id built from the name (`gb:author:owen-brackett`), and adds the book under it. This only happens when OpenLibrary was really asked and has no record of that name at all. The rules, plainly:

- **OpenLibrary has to be in use.** If OpenLibrary is switched off (it is a toggleable enricher, and it is skipped when it is not part of your provider set), Bindery cannot tell that nobody knows the author, so you still get the message. Turn OpenLibrary on and try again.
- **A failed OpenLibrary lookup still refuses.** Try again once it answers.
- **An OpenLibrary record with the same name blocks it, even one with no books.** That is probably the real person under a thin record, and a second author beside it would be a duplicate. Add the author from the Authors page by that OpenLibrary record instead.
- **A different spelling is not detected.** If OpenLibrary knows the author as "J. R. Smith" and Google Books says "James Smith", Bindery sees two people and makes a new author. Merge them by hand afterwards.
- The volume must be from Google Books, and the name needs at least one letter or digit.
- The same name always gives the same id, and an author already in your library with that name is reused first. Two different people with exactly the same name share one author. Under multiple users with tenancy on, each account that adds the author gets its own row for it (see [multi-user](multi-user.md)); with tenancy off there is one row and a second account adding it gets "author already exists".
- If the same person later turns up on OpenLibrary you will have two authors, because Bindery does not upgrade a `gb:author:` row in place the way it does for German National Library ones. Merge them by hand.

Google Books cannot list an author's other works, so it never adds or removes books for such an author. Refreshing one still asks the name based sources (Hardcover when it is on, and Audible for audiobooks), which can add books matched by name. Add the author's other Google Books titles one at a time.

Adding an author from a typed name on the Authors page is not supported for authors that no provider knows.

## Why does the metadata button say "Link metadata" on some authors and "Find better metadata" on others?

The button is on every author's page. Only its wording changes, and the wording tells you what Bindery thinks it is doing:

- **"Link metadata"** means the author is not linked to a metadata provider yet, or was created from an **Audiobookshelf / Calibre import** (those use `abs:` / `calibre:` foreign IDs). The button attaches a real provider record.
- **"Find better metadata"** means the author is already linked. The button searches the providers for another record to relink to, which is how you move an author whose catalogue came from the wrong record or the wrong provider.

Relinking is valid either way, so an author with a full description, image and ratings still offers it. Before v1.35.0 the button was hidden on authors whose record already looked complete, which left a well described author with a wrong catalogue reachable only through the API.

## Books are filed under the wrong author after a Calibre import

Symptom: a Calibre library imports, and an author you own dozens of books by
has no author page at all. Their titles are on somebody else's page, usually a
co-author or a joint pen name. On an affected version (before v1.32.2) the log
shows lines like:

```
DEBUG calibre import: alias record skipped error="alias \"Isaac Asimov\" already points at author 1125 (refusing to reassign to 105)" name="Isaac Asimov"
```

On a current version the import reports the same situation as it steps over the
bad alias instead of obeying it:

```
INFO calibre import: ignoring untrusted author alias name="Isaac Asimov" aliasAuthor="Janet Asimov" aliasAuthorID=1125
```

The scan then lists those books on **Import → In your library** as by an
author who is not in your library, because the name only exists as an alias.

What happened: for a book credited to several people, the import used to record
every co-author as an *alias* of the first credited author ([#1684](https://github.com/vavallee/bindery/issues/1684)).
An alias means "another name for this same person", so from then on every book
by that co-author resolved back to their collaborator, and they never got an
author row of their own. Which author survived came down to Calibre book id
order, which is why it looked arbitrary. Rolling the import back does not undo
it: aliases are shared entities, so a rollback leaves them in place.

### Fix

Upgrade, then re-import. Co-authors are no longer recorded as aliases, and an
import now ignores an existing alias unless something backs it up, so the real
authors get created on the next run. Nothing is deleted for you, because the
database cannot tell a co-author alias apart from a legitimate one.

To tidy up the leftovers, open the author page the books were wrongly filed
under, find the wrong names in the **Aliases** list, and use the remove button
on each. Books already attached to the wrong author stay there: move them with
**Merge authors** on the Authors page, or edit the book's author directly.

An alias is still honoured when it carries real provenance (an author merge, or
a provider record), when it is simply a spelling variant of the author's own
name, or when it is a latin-script name on a non-latin author (the "Murakami"
to "村上春樹" case). Those keep working exactly as before.

## Searching an author's Latin name does not find them

An author stored under a name in another script, such as 村上春樹, is found by
a library search for "Murakami" only through a Latin alias. Bindery saves the
metadata provider's Latin alternate names as aliases when you add the author,
and also on a metadata refresh (the Refresh button, Refresh all, and the scheduled
background refresh) when the author has no Latin alias yet. An author that came
in through a library import or an older version picks them up on its next
refresh. Check the **Aliases** list on the author page.

Only Latin names on an author whose own name is in another script are saved
this way, plus the plain spelling of an accented name ("Jo Nesbo" for
"Jo Nesbø"). Other alternate names a provider lists are often co authors or the
writers behind a pen name, so they are never saved as aliases.

A refresh only fills the gap. Once the author holds one Latin alias, it does
not add more, so removing a wrong one while keeping a right one sticks. If you
remove every Latin alias, the next refresh saves the provider's again; add one
correct alias by hand to stop that.

## An author has far fewer books than they should after a refresh

The catalogue sync filters the works the metadata provider returns before creating book rows, so a refresh can legitimately end with far fewer books than the author has written. After the refresh finishes, the author's page shows a note above the book list saying how many works were skipped and by which filter — reload the page if the refresh was still running when you last looked.

The usual culprit is the **allowed languages** list on the author's metadata profile (`Settings → Metadata Profiles`). Two halves of that setting drop books:

- **The language list itself.** A work whose language is outside the list is skipped. Foreign-language editions of an English author are the common case.
- **"When book language is unknown".** OpenLibrary carries no language on many *work* records, so a large tail of an author's catalogue arrives with no language at all. Set to **fail**, every one of those is skipped too — which is what turns "a few translations were dropped" into "most of this author is missing". Setting it to **pass** and refreshing again brings them back.

Two more settings on the same profile drop books by looking at the work's **editions** rather than the work itself:

- **Min pages.** A work is skipped when no edition of it reports a page count at or above the floor. A work whose editions carry no page count at all is treated as unknown and kept, not skipped.
- **Skip missing ISBN.** A work is skipped when no edition of it carries an ISBN. A work the provider returns no editions for counts as missing and is skipped too.

Both read the full edition list. Older versions fetched only the first 50 editions of an OpenLibrary work, in an order OpenLibrary does not sort, so a heavily reprinted title whose ISBN or page count happened to sit further down the list was skipped even though it qualified. If either setting is on and books went missing that way, refresh the author again after upgrading.

The skip counts are also in the log (`Settings → Logs`): the `author books synced` line carries `added`, `matched`, `failed`, `total` and one counter per filter, including `skipped_language`, `skipped_junk`, `skipped_media_type`, `skipped_part_books`, `skipped_missing_date`, `skipped_min_pages`, `skipped_missing_isbn` and `skipped_fractional_position`. It is logged at WARN when a filter or a failed write dropped something, and at Info when the only skips were ones you configured on purpose (`skipped_excluded`, `skipped_not_accepted`). Per-book detail (which title, which language) is at DEBUG.

## Numbered books of one title show up as a single book

OpenLibrary lists some sets under one title and keeps the number in the subtitle: the four Super Powereds novels are all titled "Super Powereds", with "Year 2", "Year 3" and "Year 4" as subtitles. Older versions ignored the subtitle, so an author refresh merged the set into one book (#4500). Bindery now adds the subtitle to the title when at least two records under one title carry different numbers, so they arrive as "Super Powereds: Year 2" and so on.

What counts as a number: a number of up to three digits, alone or after Year, Book, Volume, Vol, Part, Episode, Season, Issue, Number or No. Anything else is not a volume and merges into one book as before: a subtitle that describes the book ("A Novel", "Unabridged", "The Complete and Uncut Edition"), an edition number ("Edition 7", "Version 2"), a spelled out number ("Book Two") and a volume word in another language ("Teil 2", "Band 3").

What to expect:

- **A record with no number becomes its own book.** When one record of the set has no numbered subtitle on the work or on its editions, or OpenLibrary fails to return its editions (logged at WARN as `could not read the editions of a record that may be a numbered volume`), it keeps the plain title. Bindery does not guess which volume it is: it is created as a separate "Super Powereds" book beside the numbered ones. If it turns out to be a copy of one of the numbered books, exclude it: unlike a delete, that survives the next refresh.
- **The first refresh after upgrading can add books.** The rule is the same wherever the titles come from, your library or the catalogue: once one author has at least two differently numbered titles under one main title, the plain title and each numbered title are separate books, and a book in your library no longer stands in for a record on the other side of that line. Before, one book absorbed all of them. On an author that is monitored with **Monitor new items** on, the refresh adds what is now missing:
  - A book with the plain title, and numbered records in the catalogue: the numbered ones are added beside it. It makes no difference whether your book is linked to the OpenLibrary record with the plain title or has no OpenLibrary link at all (an Audiobookshelf or Calibre import). A "Title" you own with catalogue records "Title: Part 1" and "Title: Part 2" is this case too, when the catalogue has no record with the plain title.
  - Numbered books, and a record with the plain title in the catalogue: the plain one is added beside them. Books "Title: Part 1" and "Title: Part 2" with a catalogue record "Title" for the whole work go from two books to three.

  Exclude the ones you do not want. An author that is unmonitored or set to *Don't add them*, which is how imports create authors, gets nothing added. A book that an older version already merged is not affected either: see the last point.
- **An exclusion covers only its own title.** Excluding "Saga: Volume 1" does not keep a record with the plain title "Saga" out, and excluding "Saga" does not keep the numbered books out. Exclude each one you do not want.
- **Imports are unchanged.** The Calibre and Audiobookshelf imports still match a book by title with the older one sided subtitle rule, so a book with the plain title can still be matched to one numbered book of a set. Check such a match in the import review, or use **Re-bind**.
- **A book you made by hand is left alone.** A hand made "Super Powereds" still keeps every record of that title out, numbered or not, the same as before. Delete it or use **Re-bind** if you want the numbered books.
- **"Book N" and "Part N" beside the plain title are still one book.** When the catalogue has a record with the plain title as well as records titled "Book 2" or "Part 2" of it, the numbered ones are treated as parts of the plain one and dropped before anything else looks at them, as in older versions. This is the rule that stops a novel's split printings from showing up as separate books. Sets numbered Year, Volume and the other words above are not affected by it.
- **A library merged by an older version is not split by upgrading.** The merged book remembers every OpenLibrary record it absorbed, so a refresh keeps resolving all of them to it. To split it:
  1. Check that the author is monitored and that **Monitor new items** is not *Don't add them*. A refresh adds no books to an author that is unmonitored or set that way, so with either one the delete below leaves you with no book at all until you change it and refresh again.
  2. Delete the merged book. Its files stay on disk unless you choose to delete them too.
  3. Refresh the author. The books come back, one per number.

## Ebooks lost their file extension after Rename files

A template without a dot before `{ext}`, such as `{Title}{ext}`, renames
`Title.epub` to `Titleepub`. Fix the ebook template (Settings → File
Naming) to `{Title}.{ext}`, then run Rename files again. Bindery gets the
extension back from the file's rename history or its contents and moves the
file to the corrected name. A file where neither answers is listed as Error and
left alone; rename it by hand or use the `from` path in its Rename history row.

Folders named `Title.` (and `Title. (2)`) come from `{ext}` in the audiobook
folder template, which has no extension to fill in. Remove it; Bindery now
refuses to save that.

## A book shows a file path that no longer exists

Symptom: you moved or renamed a book's file (or the folder holding it), scanned, and the book still shows the old path. It keeps saying **In library**, download and delete act on a file that isn't there, and rescanning changes nothing.

What happens: Bindery tracks files as rows, and registering a file at a new location *adds* a row rather than replacing the old one, so the book ends up owning both. Older versions always rendered the oldest row, so once the old path was dead it stayed on screen ([#2186](https://github.com/vavallee/bindery/issues/2186)).

Fixed (#2186): a book now renders whichever of its tracked files still exists on disk, and a **Scan Library** run also repairs books that were already stuck this way, so on a current version the fix is to scan once. The row for the old location is deliberately *not* deleted. To clear it, open the book, find the dead path in the **Files** list, and use **Forget this file**, which drops the tracking row only and never touches the filesystem.

Two things this does not do:

- It does not find the file for you. Bindery only knows about the new location once a scan (or an import) has registered it, and a scan only matches files to books already in your catalogue (see rule 1 in the [User Guide](User-Guide-Wiki.md#1-library-scan-is-a-reconciler-not-an-importer)). A file moved *outside* your library root is not found at all.
- It does not react to a storage outage. If a mount is temporarily unavailable then every path under it looks missing at once, so Bindery deliberately keeps showing what it showed before rather than acting on the absence. Nothing is deleted or reset, and the books come back as they were when the mount does.

If you reshape your library regularly, **Rename files** on the book or author page is the supported way to do it: it moves the file *and* repoints the same tracking row at the new location, so there is never a second row to clean up.

## A book is registered to a folder shared with other books

Older versions could register a whole folder as one audiobook's path when that folder was shared: an author folder (a loose `Author/Title.m4b` adopted from Unmatched files) or a series folder of single file audiobooks (`Author/Series/One.m4b`, `Two.m4b`). Rename files then moved the folder with the other books in it.

Current versions register each of those books by its file, and a scan no longer records a shared series folder for the first book in it.

Rows an older version already wrote are not repaired by themselves, because a row cannot say which files in the folder belong to its book. To spot one, open the book and look at the **Files** list: an audiobook path that is an author or series folder, not the book's own folder. The library scan also logs `a book is registered to a folder that holds several audiobooks` with the path.

**Delete with files leaves a folder it cannot account for.** When a book's registered path is a folder, Bindery removes it only if every file in it is accounted for as one book's. Otherwise it keeps the folder and every file in it, and still deletes the book. The folder is kept when it:

- is, or contains, a library root, or cannot be read;
- holds no book file, more than one audio file, or more than one ebook file, anywhere below it. An ordinary book split into numbered mp3 tracks or `CD1` and `CD2` folders is kept too, because several files cannot be told from several books. Audio counts in many formats, including `.aax`, `.aaxc`, `.wma`, `.wav`, `.mka`, `.ape` and `.aiff`;
- holds an audiobook and an ebook whose names (ignoring case and the extension) differ, or book files both directly in it and in a subfolder, or in more than one subfolder (an `Extras` folder with a PDF counts);
- holds any other file that is not this book's cover or metadata: another book's cover or notes, the author's or series' art, a book in a format Bindery does not track (`.kfx`, `.zip`, `.docx`), a video or ringtone (`.mp4`, `.webm`, `.3gp`, `.m4r`), scans, a hidden folder, a file with no extension. This book's own are a `.jpg`, `.png`, `.webp`, `.gif`, `.nfo`, `.cue` or `.opf` named like a book file beside it, and `cover.jpg`, `folder.jpg` or `metadata.opf` (also `.jpeg` and `.png`) in a folder that holds the book file itself and is not directly under a library root. A cover or a file named like the folder is never trusted, because it can as well be the author's or the series' art. macOS `._` files, `.DS_Store`, `Thumbs.db` and `desktop.ini` are ignored.

A single book folder, such as one `.m4b` with its cover, or an `.m4b` and an `.epub` of the same name, is removed whole as before. Bindery does not read tags or guess from names for this, because tags and names cannot separate a book in parts from a series of books. Some folders of one book are kept for the same reason: an `.epub` with a `.mobi` of the same name, a book with a booklet PDF, a book with a cover named for the folder, and a folder directly under a library root with a `cover.jpg` (which may be the author's). The one thing this can still remove is art, never a book file in any format: the author's or the series' `cover.jpg`, `folder.jpg` or `metadata.opf`. It goes when the registered folder holds exactly one book file and is not directly under a configured library root, because that cannot be told from a book's own cover. This happens with a `Root/Genre/Author` layout, a root configured above the library (`/mnt` with the books in `/mnt/books/Jane`), per user folders under one shared root, a nested root plus a genre folder, and a series folder holding one book.

The log says `book delete: the book is deleted but its registered folder and every file in it stay on disk`, with the path and the reason. The delete answers as before and adds the response header `X-Bindery-Files-Kept` with the number of paths left on disk. The format delete on the book page (**Delete files**) changes nothing only when every path was kept: it then answers 409 with the reason, the book keeps its file record and its status, and it is not searched again, so the book page shows the error. When the same request also removes another file of the book (for example its ebook, while a multi track audiobook folder is kept), it answers 200 with the header, keeps only the folder's record, records the kept paths in the book's history as `kept`, and takes the book back to Wanted. A monitored book can then be searched and downloaded again next to the kept folder, so unmonitor the book before deleting a file when other files of it stay. Deleting one file of a book with `delete=true` answers 409 for such a folder too. Bindery has no delete action for those files. After the next scan they are listed under **Import, In your library**, where you can adopt each into its book. To remove them, delete the folder on the host. A file the book tracks by its own path is still removed through that row, and a file another book tracks is never removed.

To spot an old row, open the book and look at the **Files** list: an audiobook path that is an author or series folder, not the book's own folder. The library scan also logs `a book is registered to a folder that holds several audiobooks` with the path. To fix a row, use **Forget this file** on the book, run a library scan, and adopt each book from **Import, In your library**.

## "path is outside the configured library roots" or "Bindery cannot read this file"

These come from the Import page and the **Reassign file to another book** window, and they mean different things.

**"Bindery cannot read this file: NAME."** The path sits inside one of your library folders, but Bindery could not open it. The file was moved or renamed, the drive is not mounted, or the account Bindery runs as is not allowed to read the folder. A file that is itself a link to something missing gets the outside roots message below instead, deliberately. Older versions reported this case as "outside the configured library roots" even though the root they listed contained the file ([#3332](https://github.com/vavallee/bindery/discussions/3332)). Check with the container's mounts, because the path that matters is the one the container sees. The Bindery image has no shell or `ls`, so borrow its volumes in a throwaway container running as the same user (`user:` in Compose, here `1000:1000`):

```
docker run --rm --volumes-from bindery --user 1000:1000 busybox ls -l "/books_drive/Audiobooks/Author/Book/file.mp3"
```

Check the bind mount too: the host folder must be mapped to the same path in the container, the drive must be up when the container starts, and `user: "UID:GID"` in Compose must be able to read it. On Docker Desktop with WSL a drive that was unmounted or slept can leave a stale mount, so restart the container after it is back. If the file really was renamed, use **Forget this file** on the book and let a scan register the new name.

**"path is outside the configured library roots: ..."** The path does not resolve under any listed root. That is what you get for a file outside them, for a link inside a library that points out of it, and also for a file that does not exist outside them, and for a link that points at nothing or loops back on itself, because Bindery deliberately answers the same way whether or not anything is there. The message does not mean the file exists. Either add the real folder in Settings, Root Folders, or replace the symlink inside your library with the file itself. A link that points out of a root is refused on purpose.

## A scan leaves files unmatched

Go to **Import → In your library**. Every book the last scan could not match
is listed there, one row per book, with a sentence saying what the scan found
and what to do: add the missing author and scan again, confirm a suggested
book, or choose one. Adopting registers the files where they are and can be
undone. The full walkthrough is in the user guide under [Adopting files
already in your library](User-Guide-Wiki.md#adopting-files-already-in-your-library).

A few things that look wrong but are not:

- **A file you expected is not listed.** Symlinks are never listed, and a file
  whose folder resolves outside your library folders is skipped. Replace the
  link with the file, or add the real folder as a root.
- **The list did not change after the volume came back.** A scan that finds no
  files at all changes nothing on the list, so an unmounted library does not
  erase your decisions. Scan again once it is mounted.
- **A folder ending in a dot, or with other capitals, shows as new on Windows.**
  Windows drops a trailing dot or space from a folder name and keeps an
  existing folder's capitals. Bindery now leaves those off when it names a
  folder, and a Windows install treats paths that differ only that way as the
  same file, so nothing needs rewriting. This applies to Bindery running
  natively on Windows. A Linux host or Docker container reading a Windows share
  still sees the names as different files, macOS case insensitive volumes are
  not folded, and reserved names such as `CON` are untouched.
- **A row you ignored is gone for good.** It is on the **Ignored** list, and
  **Unignore** brings it back.

If you file a bug about a row, include the reason code that shows when you
hover its sentence.

## Collecting logs for a bug report

`Settings → Logs` is the whole log store, so you don't need shell access to the container (rootless images give you nowhere to `cat` a file anyway). Entries age out on the retention window, fourteen days by default, so collect the logs while the problem is recent. The window is the **Log retention** setting on the Logs tab if you need longer.

Filter down to the problem first — level, component, a search term, and a date range around when it happened — then click **Download** next to *Clear filters*. You get a plain-text file named `bindery-logs-<timestamp>.txt` containing exactly the entries the table was showing, with a header block recording which filters produced it. Attach that to the issue.

Notes:

- One entry per line, `timestamp LEVEL [component] message key=value`, so it stays greppable and pastes cleanly into an issue.
- API keys, tracker passkeys, tokens and signatures that appear in logged URLs, and the token in a Discord, Slack, Telegram, Teams, Home Assistant, Apprise or ntfy.sh webhook URL, are replaced with `REDACTED` on the way out, as are passkeys and download tokens that private trackers put in the URL path and `user:pass@` credentials written into a URL. Still skim the file before posting, since paths and book titles are not redacted.
- An export stops at 50,000 entries and says so in the last line of the file. If you hit that, narrow the level or the date range.
- Admin-only, like the rest of the Logs tab.
- Turn the **Runtime level** up to `DEBUG` before reproducing if the default output isn't enough; entries are persisted, so the download picks them up after the fact.
