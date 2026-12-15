# Enhanced Hardcover Series

Bindery can use a saved Hardcover API token to improve the Series page with token-backed series search, manual and automatic Hardcover links, catalog diffs, and missing-book fill.

This page is the user-facing companion to the deployment notes in [`docs/DEPLOYMENT.md`](./DEPLOYMENT.md#enhanced-hardcover-series-data-deployment-note).

## What It Does

When enhanced Hardcover series data is enabled, Bindery can:

- create, rename, shortlist, delete and merge local series from the Series page
- add existing Bindery books to a local series with a position number
- search Hardcover for the matching catalog series
- link or unlink a local series to a Hardcover series
- compare the local series against the Hardcover catalog
- show present, missing, local-only, uncertain, and covered (split-edition) catalog entries
- add one missing Hardcover book, or add all missing books for a linked series
- create wanted and monitored book rows for missing catalog entries and queue searches for them

Local series management remains available without the enhanced Hardcover feature. Hardcover-backed search, linking, catalog diffs, and catalog-based missing-book fill are hidden until all enablement requirements are met.

## Before You Start

Enhanced Hardcover series data requires:

- a saved Hardcover API token in `Settings -> API Keys`
- the **Enhanced Hardcover series** toggle enabled in `Settings -> API Keys`

If either requirement is missing, Bindery hides the enhanced controls and the enhanced API endpoints return `404`. Existing local series data keeps working. Operators can still disable the feature for the whole deployment with `BINDERY_ENHANCED_HARDCOVER_API=false`.

## Series Workflow

Use **Search series...** at the top of the Series page to filter your local series by title instead of using browser Find in a large collection. Matching ignores case and accents; clear the field to show all series again. This local search is available without enhanced Hardcover data.

Next to the search, the filter buttons narrow the list without changing anything:

- **Missing books** shows series whose card has a missing badge. **Complete** shows series with at least one book and no missing badge. Both use exactly the count on the badge. Without enhanced Hardcover data that is the books in the series you have not imported, leaving out excluded books. With it, the badge can also count Hardcover catalog books that are not in your library: the linked series' book count until you open the card, then the exact catalog diff. Bindery never loads a diff per series just to filter, so opening a card can move it between the two; the open card stays listed until you pick another filter.
- **Not linked to Hardcover** shows series with no Hardcover link. It appears only when enhanced Hardcover data is on.
- **Shortlisted** shows series you added to your shortlist.

With **Missing books** selected, a further row narrows by release date: **All missing**, **Released** (dated today or earlier) or **Upcoming** (dated later, or no release date). It is kept in the address as `?missing=released` or `?missing=upcoming`. With Hardcover linking on, catalog books you do not have count here only once the series card has been opened.

A second row of buttons filters by how many books a series holds: **Any size**, **1 book** and **2+ books**. It uses the number of books the series already lists, so it needs no Hardcover data. It is a quick way to see the one book series in a large library. It combines with the status filter and the title search, and the "N of M series" count follows it.

The filter combines with the title search and is kept in the page address (`?filter=missing`, and `?size=single` or `?size=multi` for the size), so reloading, going back or sharing the link keeps it. Filtering never marks books wanted, monitors them, runs searches or fills gaps.

1. Open **Library → Series**.
2. Create a series manually, or open an existing series populated from your library metadata. With enhanced Hardcover data on, **Add Series** also has a search box: type a title, press Enter or **Search**, and each result shows its author, book count and the first few book titles so you can tell near-identical series apart. **Add** creates the series already linked to that Hardcover series and opens it with its catalog diff, so the books you do not have yet are listed as missing. Nothing is added to your library until you choose to, one book at a time or with **Fill gaps**. If that Hardcover series is already in your library, Bindery opens the existing one instead of making a second. The name field is still there for a plain manual series.
3. Use **Add Book** to attach existing Bindery books and set their series positions.
4. Use **Search** to find a matching Hardcover series.
5. Pick the correct Hardcover result, or remove a bad existing link. Each candidate carries a **View on Hardcover** link so you can open it before choosing, which matters most for light novels, where the novel, its manga adaptation and a spin-off all come back under near-identical names.
6. Open the linked series to load the Hardcover catalog diff. The linked series shows the same **View on Hardcover** link, so there is always a way back to the record it is bound to.
7. Optionally use **Set genre** before adding books. The override is applied to current and newly added books in the series and locked against metadata refresh.
8. Use **add** on a single missing row, or **add all** / **Fill gaps** to queue every missing catalog entry.

Added Hardcover books are created as wanted and monitored rows. Bindery then queues indexer searches the same way it does for other wanted books, unless **Auto-grab** is switched off in `Settings -> Metadata Profiles`. With auto-grab off, fill still creates the books and marks them wanted and monitored, and queues no searches at all: grab them by hand from the Wanted page when you are ready.

## Where Series Come From

Most series rows are not created on the Series page at all. They arrive when Bindery syncs an author's catalog: each work the metadata providers return carries its series membership, and Bindery upserts that series and links the book to it as the book is created.

When Hardcover enriches an author whose works come from OpenLibrary, both providers can claim a series for the same book. Hardcover wins. Its series carry a stable catalog id and a position, while OpenLibrary parses a free text string, and keeping both would create two local series for one real one and put the book in each. Providers other than Hardcover only fill in a series when the work has none yet.

Refreshing an author links the series of the books you already have, not only the ones the refresh creates. That is how an imported library gains its series: point the author at the metadata record you want and refresh, and each book the provider puts in a series is filed under it. A link that is already stored is left exactly as it is, position included, so a position you corrected by hand survives every later refresh. Nothing is unlinked, and a book already in a series keeps that series even when the provider now names the same one under a different catalog id. Matching those two up ignores case, spacing, apostrophes, a parenthetical suffix and an inverted article, so a stored "Expanse, The" and an incoming "The Expanse" count as the same series.

Hardcover sometimes files an edition as a series of one: an omnibus, a boxed set, a complete collection, a coloring book or a run of single comic issues. Bindery no longer turns those into series cards. When Hardcover's series for a book is an edition wrapper, the book is simply not linked to it, and the book's next real series, if it has one, becomes its primary series. Two things count as a wrapper:

- A series title that names an edition on its own: "single issues", a trailing "complete collection" or "ultimate collection" ("The Ultimate Collection of X" is a real name and stays), "coloring book", a trailing "Omnibus", or a trailing "Box Set" (optionally followed by a number or a volume range, like "Box Set 1: Volumes 1-23"). "box set" inside a title ("The Boxed Set Murders") does not count.
- A book whose title is the series name plus only edition words ("The Liveship Traders Trilogy" under "The Liveship Traders", "Discworld Complete Collection" under "Discworld", "One Piece, Vol. 3 Box Set" under "One Piece"). A series title ending in a volume marker ("Dresden Files: Storm Front Volume II") counts only when the book is that same volume, with the same number, under a shorter name ("Storm Front, Volume 2"; "Storm Front, Volume 3" keeps its series). "Fate/Zero Vol. 2", "Gundam: Volume 4" or "Star Wars: Darth Vader (2015) Volume 1" keep their books.

Numbered volumes ("Naruto, Vol. 3", "Saga, Volume 3"), a subtitle ("Book One of the X Trilogy") and a real series with a word like "Collection" or "Complete" in its name are left alone. A numbered omnibus or deluxe volume of a real series ("Attack on Titan Omnibus 1", "Foo Omnibus Vol. 2", "Foo Vol. 2 Omnibus", "Berserk Deluxe Edition Volume 1") is still a member of that series: a number anywhere beside the word "Omnibus" is its position. A bare "Attack on Titan Omnibus" has no position, so it is the single wrapper edition and is dropped. A series named by one generic word ("Stories", "Set") is never wrapped by "Collected Stories". The list is English only and deliberately short, so a wrapper in another language (or in CJK or Cyrillic) still shows up as a series.

Consequences worth knowing:

- If you only own the wrapper, such as "The Complete Chronicles of Narnia" or "Discworld Complete Collection", that book is not linked to the Narnia or Discworld series. That is by design.
- Series mode monitoring (author monitor mode "series") decides from the provider's series references, so a boxed set whose reference was dropped is no longer auto monitored because of a monitored series. Monitor it by hand if you want it.

The rule runs on every Hardcover sync, so it holds across re-syncs, and it only applies to series Bindery would create from a Hardcover reference. A series you create or link yourself is never touched. Series rows already created stay where they are; nothing is deleted. Author sync never unlinks. Rebinding a book to a Hardcover record replaces the book's series links with the new record's, except that a series the new record is only an edition wrapper of is kept (rebinding to "The Liveship Traders Trilogy" keeps the link to "The Liveship Traders"). Merge old rows into a real series or leave them, as before.

Two more limits are worth knowing:

- A series that came from Hardcover metadata is linked to the Hardcover catalog as it is created, because the provider supplied the catalog id exactly. The link records 80% confidence rather than a perfect score, since only that identity is known at that point and nothing about it was matched against the catalog. Series from other providers are local series like any other, and linking them is the manual step described below.
- Series created before this behaviour existed keep no link. Use **Search** on the series to link them, which also unlocks the catalog diff and missing-book fill for them.

## Automatic Links

When you click **Search** on an unlinked series, Bindery first attempts an automatic match. It only auto-links when the top Hardcover candidate is confident, not ambiguous, and has local evidence:

- matching local book titles or catalog overlap, or
- author agreement with books already in the local series

If that evidence is missing, Bindery shows candidates for manual selection instead of linking automatically.

## One Series Per Hardcover Series

A Hardcover series is held by at most one series in your library. When an author sync, an Audiobookshelf import or a Hardcover list sync meets a Hardcover series you already linked to a series of your own, it files the books under your series instead of creating a second one. Choosing a Hardcover series for a series (or adding one) when another series already holds it is refused with a message naming that series, and automatic linking skips it. To combine two series, use merge on the Series page.

Libraries that already hold two series for one Hardcover series are not changed. Bindery logs a warning at startup naming the Hardcover id and the series ids, so you can merge them.

## How the Catalog Diff Binds Local Books

The diff pairs each local book in the series with at most one catalog entry, in two passes. A local book whose provider ID matches a catalog entry binds to it first, whatever the library order. Only then are the remaining local books matched by title, and a title match is never allowed across positions: a book the series files at position 4 cannot bind to catalog volume 9 however similar the titles are. Title matches are made in order of each book's best score, ties in library order. A book whose best entry is already taken moves on to its next best, unless a book with the same title holds an entry it matches better than that next best. The same title means the same numbers, and two titles at least as close to each other as the book is to that entry. The two rows are then copies of one book (a duplicate import, or an ebook and an audiobook row) and the second is listed as Local only, with or without stored positions: a second copy of The Way of Kings does not claim The Way of Kings Prime, which stays in Missing. That is logged at DEBUG as `series diff: local book is a second copy of a book already bound, left Local only`. A book whose best entry went to a different book, such as "He Who Fights with Monsters 4" losing the bare series title to volume 1, is not a copy and moves on to its own entry.

Title matching is still a similarity score, and it has known limits. Books that score the same against one entry take it in library order, so the pairing can change with that order: with catalog titles like "The Primal Hunter 1" and local titles like "The Primal Hunter 13: A LitRPG Adventure", volume 13 can take catalog volume 1, and a second copy of volume 1 then takes catalog volume 13. For the same reason a book that moves on can land on an entry it only resembles when nothing closer is free. Stored positions on both sides limit those two to entries that share a position, because a title match never crosses positions. A second copy whose title differs from the first is not recognised as a copy: "The Way of Kings: Book One of the Stormlight Archive" beside "The Way of Kings", with both rows and The Way of Kings Prime filed at position 1, still takes Prime.

Every binding decision is logged at DEBUG as `series diff: local book bound to catalogue entry` with the local and catalog IDs, positions and whether it was matched by identity or title, so a wrong pairing can be read straight out of the log.

## Missing-Book Fill

Missing-book fill uses the linked Hardcover catalog as the source of truth for missing entries. Bindery skips catalog books that already exist locally as excluded titles, so excluded books are not silently re-added. That skip applies to the excluded title itself, not to other books whose titles it happens to contain, so an excluded box set does not stand in the way of the volume it is named after.

Catalog entries whose titles name a box set rather than a book ("box set", "boxed set", "collection set", "3 Books Set", a trailing "(Set)") are never created by fill, the same way they are pruned from an author catalogue on ingestion. They are still listed in the diff, so clicking **add** on one does nothing and reports nothing queued.

The fill action may create new authors and books from Hardcover metadata when the catalog entry is not already in Bindery. Those books are linked back to the series with the catalog position.

**Fill gaps** and **add all** apply the author's metadata profile to every book they would create, the same filters an author catalogue sync applies: skip part books, skip missing release date, skip fractional series positions, minimum editions, allowed languages, minimum pages and skip missing ISBN. The fractional position filter reads the book's number in every series Hardcover files it under, so a novella at 7.5 here that is 1 in a separate novellas series is created. A book a filter rejects is not created, and the result line says how many the profile skipped. An author new to the library gets the default profile. The single row **add** is an explicit pick of one book, so it is not filtered, the same way adding one work from an author page is not. A book that is already in the library is linked to the series whatever the profile says.

When fill re-queues the books already in the series, it also leaves out any that are unmonitored and not imported and that the profile's skip part books, skip missing release date or skip fractional series positions filter rejects, so a fill no longer puts those back on Wanted. The fractional position filter judges a stored book by its number in every series it is in, not only this one: a novella at 7.5 here that is 1 in a separate novellas series is queued. It reads those numbers from the series links in your library and from the Hardcover catalog of this series. If the catalog cannot be read, the fill does not use that filter. It reads those numbers from the series links in your library and from the Hardcover catalog of this series. If the catalog cannot be read, the fill does not use that filter. A book with a file, for example one wanted in both formats with only the ebook on disk, is never left out by that filter. A book that is already monitored, for example one you added by hand, is queued as before. A book with no known language is not rejected by the language filter during a fill, whatever the profile does with unknown languages, because Hardcover series entries carry no language; it is resolved later. The other filters need a fresh provider lookup; use **More → Reconcile catalogue…** on the author to apply every filter to books already stored.

Some catalogs list a novel's own split edition beside it, such as "The Way of Kings, Part 1" and "Part 2" at 1.1 and 1.2 under "The Way of Kings" at 1. A book counts as such a split part when both hold: its position is a fraction under the whole's position, and its title is the whole's title followed by "Part N" (a subtitle after the marker is ignored). Position alone is not enough: a real novella at a fractional position, such as "Edgedancer" at 2.5 beside "Words of Radiance" at 2, has no "Part N" marker and stays a normal book, and a catalog that represents a work only as its split parts, with no unsplit row at the integer position at all (Robert Jordan's Wheel of Time "Two Volume Edition" catalog is like this), never triggers the rule either, since there is nothing to cover the parts. On the Hardcover catalog diff a covered part is reported as covered, not missing: it is not counted, not offered an **add** button, and not created by fill, and appears in its own collapsed section on the Series page ("N split editions of books you own") linking to the whole that covers it. The same rule covers rows already stored locally: once the whole is imported, or monitored and not excluded, fill no longer re-queues a stored part and the scheduled wanted search no longer searches it, so a part of a book you already have is never downloaded. A stored part listed only in another series by the same author, such as a numbering where every part is its own volume ("The Eye of the World, Part 1 of 2" at 1 in "The Wheel of Time (Finnish Numbering)"), is matched by its title alone, because positions from two different series cannot be compared; a part that shares a series with the whole still needs both signals. Stored parts are marked **Split part** on the series card and are not counted as missing. If a fill from an older version left one monitored, **Unmonitor N split parts** on the series card unmonitors them in one click. Nothing is deleted, and an imported part is never touched.

The format dropdown beside **add all** sets the media type of every book the fill creates. Pick **Ebook** and the created books are ebook only, even when Hardcover lists an audiobook edition of the same work, so only one search is queued per book. Pick **Audiobook** for audio only. Pick **Both** if you want Bindery to look for both formats. Books that are already in the series keep whatever media type they were added with, so change those on the book itself.

## Monitoring a series

The **Shortlisted** switch on a series card is the series' Monitored flag. Until series checking is turned on it only marks the series. In `Settings -> Schedules -> Series checking`, pick an interval (daily, weekly or monthly) and Bindery checks each monitored series that often against its Hardcover link and adds new books as wanted and monitored, the way **add all** would. It ships off: before this existed the switch did nothing, so every series you had already switched on starts adding books the moment you pick an interval.

Beside the switch, **What to add** chooses the books a check adds:

- **Upcoming only** (the default) adds a book only when Hardcover gives it a release date that is still ahead, or on or after the day of the previous successful check. Back catalogue gaps are left to **add all**, and a book with no release date is left alone.
- **All missing books** adds everything the catalogue has that you do not.

The first check of a series has no earlier check to compare with, so it adds only books with a future release date and backfills nothing. Books released while monitoring was off are not backfilled either: switching monitoring off and on again starts from a first check. Use **add all** for the back catalogue. A check that could not add every book it meant to is reported as partial on the card, does not count as a successful check, and is retried in a few hours, so a book it missed is picked up next time.

Box sets and split edition parts are never added, the same as in a fill. A check also leaves a catalogue row alone when it cannot tell it from a book you have: it has no identifier of its own, or it sits at a position the series already holds, as a reprint or anniversary edition would. Those stay in the series diff for you to add by hand.

A book added with a future release date is listed as **Upcoming** on the Wanted page (use the Upcoming filter to show only those, or hide them). The scheduled wanted search leaves it alone until that date, so it does not fail the same search every cycle. Each check reads the date again, so a date that moves is followed, and once the date arrives the book is searched like any other wanted book. Searching from the book's page works at any time. The card shows when the series was last checked and how many books it added, or why it could not be checked: no Hardcover link, enhanced Hardcover support off, or a provider failure, which is retried in a few hours.

With multi-user tenancy on, a check adds books for the account that owns the series, and a series that holds books from more than one account is skipped.

## Merging Series

One series can end up as several rows, when a provider names it in more than one way or a provider fix renames it. **Merge…** on the series you want to keep opens a dialog to pick the others and fold them into it:

- Their books join it. A book already in it keeps its position there; a source fills a position it left empty.
- The series becomes a book's primary series where a merged one was.
- It keeps its own Hardcover link and genre override, and takes a merged series' only when it has none. It is monitored when any of them was.
- Optionally, rename it in the same step, when none of the names was right.
- The merged series are deleted. Their provider ids stay as aliases of the one you kept, so a later refresh that still reports an old id files the book there instead of recreating the old series.

The dialog previews every change, including books whose positions differ, before anything is applied. Merging is for admins.

Undoing an import (ABS, Calibre) made before a merge does not take the merged books back out of the series you kept.

## Finding Duplicate Series

A library that ran both the Calibre and the Audiobookshelf import can hold the same series twice, one row from each. The Audiobookshelf import can't tell the two apart when it links a Hardcover series, so it skips those items and counts them as `seriesLinkFailed` in the run summary.

Those pairs came from the Calibre import, which used to create its own row for every series even when one of the same title already existed. It now files into the existing series instead, when that series holds books by the same author or none yet, so new pairs stop appearing; a same titled series holding only other authors' books is left alone (see [Reading an existing Calibre library](Calibre-Integration-Wiki.md#reading-an-existing-calibre-library) for the details). When two or more copies would fit and none already holds the book, it keeps using its own Calibre row and logs `series exists more than once` rather than pick one. Pairs an earlier import made stay until you merge them here.

When that happens, admins see a banner on the Series page saying how many series titles appear more than once. **Review** lists each group with its series, their book counts, authors and Hardcover link, and the one Bindery suggests keeping: the one with a Hardcover link, else the one with the most books. You can pick a different one to keep.

- **Merge…** on a group opens the usual merge dialog with the other series already ticked, so you see the preview before anything changes.
- **Merge all N groups with matching authors** merges every group whose series share an author, in one go. It shows how many groups, how many series go away and how many books move, and asks before it runs. Each group is merged on its own, so one that fails leaves the rest done and is reported.
- A group whose series hold books by different authors is probably two different series with the same name. It is listed with a note and left out of the bulk merge, so check it and merge it by hand only if it really is one series. That is the Series page's doing: the bulk API itself only checks that the titles match.

Titles count as the same when they differ only in case, punctuation, accents, `&` against "and", a leading "The", "A" or "An" ("The Expanse", "Expanse, The"), or a trailing bracket or parenthesis that only names a format, such as `[Audiobook]`, `(Unabridged)` or `[Dramatized Adaptation]`, so "The Expanse [Audiobook]" groups with "The Expanse". Any other bracket or parenthesis is kept when grouping, so sub series such as "Discworld (Witches)" and "Discworld (City Watch)" are never offered as duplicates, and the bulk merge refuses them too. That is stricter than the Audiobookshelf import, which ignores any trailing qualifier when it looks a series up, so a pair like that can still show as ambiguous there; rename one of them if it does.

Once the duplicates are merged, the next Audiobookshelf import retries the items it recorded as ambiguous (counted under `seriesLinkFailed` in the run summary) and links them. You don't need to run a full import for that: merging two series with the same title makes those items due again. A merge of differently named series leaves them alone.

## Fixing One Book's Series

When one book is filed under the wrong series, or is missing its number, fix it from the book: **Edit metadata** has a **Series** field with the author's series, a position, and **New series…** to create one. Picking a series makes it the book's primary series and takes the book out of the one it was filed under; **No series** takes it out of every series it is in. A position is optional.

A refresh does not put a book back into a series you took it out of, here or from the series page, even when the provider still lists it there or the series was merged into another. The book page lists those series with **Restore**, and **Unlock all fields** in Edit metadata hands the book's series back to refresh. Changing series is for admins.

## Known Behavior

- Hardcover-backed controls require outbound HTTPS access to Hardcover.
- The fill action can also contact configured indexers because it queues searches immediately. Switching **Auto-grab** off in `Settings -> Metadata Profiles` stops that, for fill as well as for the scheduled sweep.
- A linked series can still have local-only or uncertain entries when local metadata does not cleanly match the Hardcover catalog.
- **View on Hardcover** is built from the series slug, which is the only identifier hardcover.app routes series pages on. Series linked before Bindery started recording the slug have none stored, so their link appears the next time the catalog diff is loaded. If Hardcover reports a series with no slug at all, Bindery shows no link rather than one that leads to a missing page.
- **Shortlisting** a series only marks it until series checking is turned on (see [Monitoring a series](#monitoring-a-series)). Fill gaps ignores the flag.
- Removing a Hardcover link does not delete the local series or local books.
- Deleting a local series does not delete linked books from your library.

## Troubleshooting

- Enhanced controls are missing: save a Hardcover API token, then enable **Enhanced Hardcover series** in `Settings -> API Keys`. If your operator disabled the deployment-wide feature flag, they must remove `BINDERY_ENHANCED_HARDCOVER_API=false` and restart Bindery.
- Hardcover test fails: verify the token at [Hardcover API settings](https://hardcover.app/account/api) and make sure Bindery can reach `hardcover.app`. Both `hc_pat_` personal access tokens and the older JWTs are accepted. The test tells you which side failed: `token rejected (HTTP 401: ...)` is a token to reissue, while `HTTP 500 (upstream returned a non-JSON response ...)` is a Hardcover outage to wait out. See [Troubleshooting](./Troubleshooting-Wiki.md#hardcover-fails-with-http-500-or-the-token-test-shows-a-hardcover-error-page).
- Search finds the wrong series: choose a different result manually, or remove the link and search again with a more specific local series name.
- Fill gaps adds nothing: check whether the missing books already exist locally, are excluded, are filtered out by the author's metadata profile (the result line counts those), or whether the linked Hardcover catalog has no missing entries relative to the local series.
- Searches are not queued after fill: check the **Auto-grab** toggle in `Settings -> Metadata Profiles` first, since it suppresses fill's searches deliberately, then verify your indexers and download-client search flow are working for normal wanted books.

## See Also

- [`docs/DEPLOYMENT.md`](./DEPLOYMENT.md#enhanced-hardcover-series-data-deployment-note)
- [`CHANGELOG.md`](../CHANGELOG.md)
