# User guide: how Bindery thinks

This page explains the flow of the app — the mental model behind the buttons.
It exists because most questions in Discord and GitHub trace back to a handful
of concepts that Bindery never states outright. If you are setting up a fresh
install, do [QUICKSTART.md](QUICKSTART.md) first; this page explains *why*
those steps look the way they do and what happens after them.

---

## The one idea that explains everything: catalogue first, files second

Bindery is **metadata-first**. The flow is:

```
metadata providers                indexers              download client
(OpenLibrary, Hardcover, …)   (Newznab / Torznab)    (qBittorrent, SAB, …)
        │                             │                       │
        ▼                             ▼                       ▼
  add an author  ──►  catalogue  ──►  Wanted  ──►  grab  ──►  download
                     (book records)  (search targets)             │
                                                                  ▼
                                                               import
                                                     (hardlink/copy into library,
                                                      rename per your template)
                                                                  │
                                                                  ▼
                                              library ──► ABS / Calibre / OPDS / Grimmory
```

You tell Bindery *what books exist* (by adding authors, importing a library,
or syncing a list). Book **records** come from metadata providers. Files only
ever **attach to records that already exist**. Bindery then works to fill the
records it is told to pursue.

If you are coming from Sonarr or Radarr you may expect the opposite,
**release-first** flow: search your tracker, pick a release, and have the
software identify and file it. Bindery does not work that way, because books
have no TVDB equivalent and no scene naming convention — reverse-identifying
an arbitrary release is unreliable. The escape hatches:

- **Search Indexers** (`/search`) — free-text search across all your
  indexers; any result can be grabbed. Reach it from the header search: type
  the text and pick *Search indexers for "…"*.
  An admin sees a line under the search box with how many indexers are
  enabled, or a warning with a link to Settings, Indexers when none is. Other
  accounts see neither.
- **Import** (`/import`): **In your library** lists the books a library scan
  could not match, for you to adopt in place ([Adopting files already in your
  library](#adopting-files-already-in-your-library)). **From a folder** points
  at a folder of files you already have and matches them to books; files already
  tracked in the library are skipped by default, and toggling **Show already
  imported** surfaces them again, e.g. to spot a corrupted file or relink one.
  In External import mode a file whose download is still handed off to your
  import tool is skipped the same way, and listed as already handed off when
  the toggle is on, so a rescan cannot drop it twice. It is offered again once
  the drop fails or is blocked, or its Queue row is removed.
  The folder browser starts at your root folders, the download directories and
  any **import source folders** an admin lists under Settings, File Naming, Import
  source folders (`import.source_folders`, one absolute path per line). A source folder is a
  place to import from, for example an old library: it is not a root folder, no
  author is filed there and it is never scanned as a library. Bindery never
  writes new files into it, but with the import mode set to move, imported files
  are removed from it, and an audiobook folder is removed whole. Mount the
  folder read only if you want a move to fail instead of delete. The
  folder must be mounted into the container, and a path outside every listed
  folder, including through a symlink or `..`, is refused. A folder with more
  than 1000 subfolders shows a notice and lists the first 1000; type the path
  to reach the rest.
  Either way a file with no catalogue match gets a metadata search, which
  creates the book (and its author, if new) and links the file to it, so an
  unmatched file is no longer a dead end.

  In **From a folder**, an audiobook's ASIN is read from its audio tags and
  from its file or folder name. A `B...` ASIN written in the name matches a
  library book with that ASIN outright, as before. A name counts as holding an
  ASIN only if the `B...` word contains a digit, so a capitalised title word such
  as `BEGINNINGS` stays in the title. An ASIN from the tags alone
  never ticks a row: a library book carrying it is offered as a candidate for
  you to pick. The metadata search box starts with the ASIN, and **Search**
  looks up that exact audiobook; **Search by title and author instead** is
  there once it has answered. Nothing is looked up until you press one of the
  two. Both ASIN forms are read: `B07X7KKYSC`, and the numeric kind
  (`177424845X`), which must be a valid ISBN-10 and, in a name, must be in
  square brackets. For a folder, up to five tracks spread across it are read and
  all must carry the same ASIN tag. The lookup needs the audnex source turned on
  in Settings, Metadata. The library scan is not affected.

  **Match all** looks up every row that has no book yet and fills in a proposal
  for you to check. A row with an ASIN is looked up by it first; otherwise the
  title and author are searched on your primary metadata provider. A proposal
  starts ticked only when it is certain: the same title by the same author, or
  an ASIN record that agrees with the file. Weaker ones are shown unticked, and
  a row with no good match gets none. Each proposal has **Change** and
  **Clear**. Nothing is added to your library until you import; the book and,
  if needed, its author are then added unmonitored in the files' format, with no
  indexer search, and removed again if the import fails. The lookups run in the
  background, a few at a time, with a **Stop** button, and stop early if the
  provider's quota runs out. Moving to another page ends the run; after a reload
  or a closed tab the page offers to resume or stop it. A row is also left
  unticked when its library book already has a file, or when unrelated files
  were proposed as the same book.

Both still end by attaching a file to a catalogue record.

The **Search library** box in the header is the other kind of search: it looks
only at what is already in Bindery. As you type it lists matching authors
(including pen names), books (by title or author) and series, and selecting a
row opens it (a series row opens the Series page with that series expanded and
scrolled into view; so does a series heading on an author page that is grouped
by series). Below the matches, *Search indexers for "…"* opens
indexer search with the same text and runs it. The last row is always *Add "…" to Bindery*, which
opens the **Add to library** dialog with the same text already searched against
your metadata providers, so a miss in the library turns into an add without
retyping. Pressing Enter with nothing highlighted opens that dialog too, even
when the list has library hits; use the arrow keys to pick a hit instead. The
library search itself never queries indexers; only that one row does.

**Where the pages live.** The top bar carries six entries. **Library** holds
Authors, Books and Series; **Activity** holds Wanted, Queue and History (plus
Requests for an admin); **Dashboard**, **Import**, **Calendar** and **Discover**
are pages of their own. Opening a group lands on its first page and a row of tabs above the
content switches between the rest, so every page keeps the address it always
had (`/activity` itself goes to Wanted). For an admin, Import carries the
number of books waiting on a decision, and Activity and its Queue tab carry
the number of failed downloads, in red. On a phone the menu lists the same
pages, indented under their group.

## Five rules that answer most questions

Almost every "why is Bindery doing that?" question comes down to one of these.

### 1. Library Scan is a reconciler, not an importer

**Scan Library** (Settings → Storage → Library, and automatically every 6
hours by default; change that under Settings → Schedules → Library scan, from 15
minutes to 7 days, applied after a restart) matches files already on disk to books **already in your catalogue**.
It never creates authors or books from files on its own. If you point a fresh
install at a folder of 3,000 epubs and hit Scan, you get a long list of
unmatched books on **Import → In your library** and an empty library, because
nothing populated the catalogue first. That list is where you can adopt them.

The sequence that works is always: **populate the catalogue, then scan**. See
[Bringing in an existing library](#bringing-in-an-existing-library) below.

When the scan attaches an ebook (EPUB, MOBI, AZW or AZW3) to a book that has
no language, the book takes the language the file declares (an EPUB's
`dc:language`, or the language a Kindle file records in its header). It only
fills a blank: a language that came from the metadata source, or one you set
by editing the book, is never changed by a scan. A file that declares no
specific language (`und`, `mul`) leaves the book blank. Books whose ebook was
already in your library before this existed get the same treatment once, in
the background, on the first start after the update; the log line
`filled book languages from tracked ebook files` says how many. If none of
those files can be opened (the library volume is not mounted yet, say), the
pass is tried again on the next start.

The scan leaves out folders that are not library content: known junk and sync
folders (`.torrents`, `.Trash-*`, `.Trashes`, `.incomplete`,
`.bindery-stage-*`, `.AppleDouble`, `.AppleDB`, `.Spotlight-V100`,
`.fseventsd`, `.TemporaryItems`, `.DocumentRevisions-V100`, `.thumbnails`,
`.stfolder`, `.stversions`, `.syncthing.*`, `.sync`, `.git`, `.svn`,
`.recycle`, `.snapshot`, and the NAS and file system folders `@eaDir`,
`#recycle`, `.@__thumb`, `.zfs`, `.snapshots` and `lost+found`, in any
letter case), any folder holding a
`.binderyignore` file (an empty file is enough; everything under that folder
is skipped), and the download folders (`BINDERY_DOWNLOAD_DIR`,
`BINDERY_AUDIOBOOK_DOWNLOAD_DIR`) when they sit inside a library folder. Other
folders that start with a dot are scanned, because a book folder can start
with one (`...And Then There Were None`, `.hack Sign`); to leave one out, put
a `.binderyignore` file in it. The same goes for the check that skips
searching for books you already have, and for importing a folder from
**Import**. Entries an earlier scan listed from those folders disappear on the
next scan.

### 2. Status and Monitored are two different switches

Every book has a **status** — its acquisition lifecycle:

`wanted → imported` (plus `skipped`)

There is no in between status. A grab in flight lives on the Queue page and is
never written onto the book, so a book stays `wanted` until its file is on disk.

Every new book record starts as `wanted`, no matter how it was created. That
is just "no file yet"; it does not by itself make Bindery do anything.

Separately, every book is **monitored** or not. Monitored means "Bindery
actively pursues this." The **Wanted page** — and the automatic search sweep —
only covers books that are *all three of*: status `wanted`, monitored, and not
excluded. A book that is `wanted` but unmonitored shows as "Not monitored" and
is left alone. Flip a single book from the switch next to the status badge on
its own page, or many at once from the Books list (select, then **Monitor** /
**Unmonitor**).

Authors have their own monitored switch, and it outranks the books: **Bindery
never searches for a book by itself while its author is unmonitored**, however
that book's own switch is set. So unmonitoring an author is enough to stop the
sweep grabbing their catalogue, and you do not have to get every book right
first. Searches you start by hand still run, on the book page, from the Wanted
page, from the author page, from series Fill and when you accept a
recommendation, so an unmonitored author is still a library you can fetch from
one book at a time. A Wanted row held back this way says so. When any row on the
current Wanted page belongs to an unmonitored author, one notice above the list
says how many, and each such row carries a short "Author not monitored" marker.
**Monitor N authors** in that notice, after a confirm, turns on monitoring for
the authors of the rows on that page only (not every page), and **View
unmonitored authors** opens Authors filtered to them. Monitoring an author also
adds them to the daily profile refresh. If the server refuses some of those
authors (they were deleted meanwhile, or, with several users, they are shared
authors only an admin may change), the message after the click says how many
were changed and how many were not found or not yours to change.

Turning an author's switch off does not rewrite their books' own switches
unless you ask it to. Both the author edit dialog and the Authors page bulk
**Monitor** / **Unmonitor** offer an "apply to existing books" box, unticked by
default; tick it to bring every book of those authors into line in one action.

Admins can use **Upload EPUB** on a Wanted row to choose or drop a single EPUB
(up to 32 MiB). Audiobook only books do not show it. Bindery copies the file into
the ebook library for that title and names it from your naming template. When
import mode is External and a drop folder is set, the file goes to the drop
folder instead, as in Manual Import, and the book stays Wanted until your library
tool has added it. A book with an ebook already in the library keeps its file and
the upload is refused. Behind a reverse proxy, allow bodies of at least 33 MB for
this to work (see the Deployment guide).

Two related labels:

- **In library** = Bindery can see at least one file for the book on disk. That is
  status `imported`, and also a `wanted` book of format *Both* that already has
  one of its two formats: it stays on the Wanted page while the other format is
  missing, and it is listed under In library as well (#3132). The Books page,
  an author page's In library count and the have / total number on the Authors
  list all use this one rule. With a format filter set, the book has to own
  that format, so Audiobook plus In library does not list a book that only has
  an ebook.
- **Exclude vs Delete**: a metadata refresh only adds books back for an author
  you monitor and have set to take new items, so for those authors deleting an
  unwanted catalogue book is temporary — the next refresh recreates it.
  **Exclude** is the sticky action for every author: it hides the book, keeps
  it out of searches, and a refresh will not recreate it under a new id either.
  To bring excluded books back, set the author page's status filter to
  **Excluded**, tick the books and choose **Un-exclude**; a single book has the
  same button on its own page.

### 3. Bindery never watches folders

Imports are driven by the download clients, not by the filesystem. Every 15
seconds Bindery asks each client over its API which jobs finished and where
the files landed, and imports from *the path the client reports*.
Consequences:

- `BINDERY_DOWNLOAD_DIR` is **not a watch folder**. Completed downloads do not
  need to be consolidated there, and dropping a file into it does nothing.
  The variable is used for validation, the storage health check, and as the
  save path Bindery hands qBittorrent.
- There is no per-protocol (torrent vs usenet) folder setting because each
  client already owns its completed path.
- Files you acquired outside Bindery are picked up only via **Import → From a
  folder**, or a **Library Scan** and **Import → In your library** for files
  already in the library folder (rule 1 applies).

### 4. Naming templates are for output, not input

> **Zipped usenet releases.** Settings, File Naming, **Extract ZIP archives of usenet downloads** (off by default) lets Bindery unpack the `.zip` that SABnzbd and NZBGet leave behind, inside its own download folders only. With it off, such a download shows *waiting for ... to be extracted* in the Queue. Limits and details: [Troubleshooting](Troubleshooting-Wiki.md#waiting-for--to-be-extracted).

The templates in Settings → File Naming control how Bindery names
and organises files **it imports itself**. The Library Scan does **not** use
them — it reads existing files with a fixed parser that prefers an
`{Author}/{Book Title}/` folder structure and reads a bare `X - Y` filename as
`Title - Author` (the *opposite* of Readarr's default order). Author folders
settle the order. The Library Scan takes the author from the author folder,
except for an audiobook whose tags name an author: there the tag wins. An
ebook's **title** comes from the file's own name, with the book folder as the
fallback, so a series or box set folder does not retitle the books inside it;
a leading position number is stripped from a folder title, so `01 - The Eye of
the World (1990)` matches as well. An audiobook keeps the folder as the book,
because its files are tracks rather than books. A file
in a folder named after the first part of its name can also be read the other
way round, as author then title, and that reading is kept only if it matches a
book by an author in your library. Bulk folder import tries it for the folder
you point it at, and Manual Import of a single file tries it inside your
library folders, both only when the usual reading matches nothing. The Library
Scan tries it first, in author folders with no book folder below them, so a
Tom Clancy file named author first goes to its own book and not to one with
Tom Clancy in its title. It skips it for an audiobook whose tags name a title,
or an author other than the folder's. Bulk folder import also takes the author
from the folder when the filename has none, or when the filename's author
matches none of the books with that title and the folder name does. Loose files with no author folder still use the
filename alone; if those are misread, move them into author folders, or use
Manual Import, which lets you pick the right book.

A release folder, one whose name carries a format tag such as `[epub]` or
`(m4b)`, like `The War of the Worlds - H. G. Wells [m4b]`, is read as a release
name when a file sits directly in it: the author and title come from the name
and the tags come off. A tagged folder with a book folder below it is still an
author folder. Initials keep their dots (`H. G. Wells`, `J.R.R. Tolkien`) so the
metadata search sees the name the way providers spell it; the same applies to
automatic import and the library scan (#3974).

Every token, the brace rules and some layouts to copy are in
[File naming templates](File-Naming-Wiki.md).

### 5. Hardlinks need one mount

The default import mode (`auto`) hardlinks a completed torrent into the
library — instant, no extra disk, seeding keeps working — but **only when
downloads and library are on the same filesystem**. Two Docker bind mounts
(`/downloads` + `/books`) are two filesystems, and `auto` silently falls back
to copying. Unraid `/mnt/user` paths and separate ZFS datasets have the same
effect even when they look like one tree. Mount a single parent
(`/data/downloads` + `/data/media`) if you want hardlinks. Full layout and
the import-mode table:
[Storage & hardlinks](Storage-And-Hardlinks-Wiki.md). Never use `move` mode
if you seed.

---

## Adding books

All roads create catalogue records; they differ in how many and what gets
monitored.

| Entry point | What it creates |
|---|---|
| **Add to library → an author row** (the **Add Author** button on Authors) | The author **plus their full catalogue** (up to 2,000 titles, after deduplication and the metadata profile's filters), monitored per the monitor mode you pick |
| **Add to library → a book row** (the **Add Book** button on Books or Authors) | One book, and only that book, silently creating its author if needed. Select a search result to review its cover and identifiers before confirming; ISBN lookups show the searched ISBN separately from identifiers reported by the metadata source |
| **Add to library → Add by hand** | One book exactly as you type it, for a book no metadata source knows. See [Adding a book by hand](#adding-a-book-by-hand) |
| **Discover → Add to Wanted** | One recommended book |
| **Series → Fill gaps** | The missing books of a linked series, wanted + monitored |
| **Series checking** (Settings → Schedules, off by default) | New books of a shortlisted series, wanted + monitored ([guide](Hardcover-Series-Wiki.md#monitoring-a-series)) |
| **Import lists** (Settings → Import / Migrate, Hardcover reading lists) | Every list item, re-synced on the Hardcover list sync interval (Settings → Schedules, 24h by default). Whether the items are also marked wanted is the per-list **Download books from this list** checkbox: on (the default) creates them monitored and queues downloads; off catalogues them unmonitored, so you can browse a Want to Read shelf in Bindery and fetch books one at a time. Authors created by a list never pull their back-catalogue in — only the listed books are added. **Sync now** starts the sync in the background and the row reports its progress, so a large shelf isn't cut short by a request timeout |
| **Library imports** (Calibre, Readarr, ABS, Goodreads CSV, author list) | Your existing catalogue — see the next section |
| **A request** from a requester account, approved by an admin on Activity → Requests | The requested book or author, added the way Add Book or Add Author would. A book request can name a language (**Default** asks for none); the admin can change or clear it when approving, and the new book gets that language locked before any search runs. A book already in the library is never changed ([multi-user.md](multi-user.md#requester)) |

**Add Author** and **Add Book** open the same dialog. Type an author name, a
title, an ISBN or an ASIN and press Enter. A query counts as an ASIN when it is
ten characters, starts with `B` and has at least one digit, so a ten letter word
such as `barchester` is searched as a title. If an ASIN lookup fails or finds
nothing, the dialog tries a title search and shows the lookup error only when
that finds nothing as well. If a book has a page on Hardcover
that the search does not return, paste the page's address
(`https://hardcover.app/books/<slug>`) or type `hc:<slug>`: that fetches the
one book straight from Hardcover and offers it like any other result, so you
can add it and then edit whatever Hardcover has too little of. This needs a
Hardcover API token in Settings → API Keys. The **All / Books / Authors** control
under the search box picks what the results show: *Books* is a flat list of
books, best title match first; *Authors* is author rows only; *All* lists
authors first, each followed by the books the provider attributes to them, with
any remaining books under a *Books* divider. **Add Book** opens on *Books*,
**Add Author** on *Authors*, and the header search on *All*. Every search looks
up both kinds, so switching views is instant, and each view shows how many
results it holds. Which button you pressed otherwise only changes the
placeholder. What you pick decides what happens next: an author row leads to the monitoring
step (quality profile, metadata profile, root folder, media type, monitor mode, auto-grab), a
book row to the single-book step (cover, identifiers, format, search on add).
Rows that already match something in your library say **In your library** with
an **Open** link instead of Select, and adding one anyway is refused with a
link to the existing record. Author rows already in your library are listed
first, so an author you have under a name in another script (村上春樹 for a
search on "Haruki Murakami") is not pushed below closer spelled duplicates.
An ISBN search, and adding a book row whose
result carries no author id (DNB results, for example), look the ISBN up
across your metadata providers. If the primary provider does not answer during
that lookup, the search or the add is refused with a message to try again once
it responds, rather than offering another provider's record and linking the
book and its author to it for good. A primary that answers without the ISBN
still lets another provider's record through.
Searches run against the metadata providers only
when you press Enter or Search, never as you type; the header library search is
the one that reacts to keystrokes, because it only reads your own catalogue.

#### Adding a book by hand

Some books have no usable record anywhere: short stories, anthology pieces, fan
translations, self published work. **Add by hand**, at the bottom of the Add to
library dialog, adds one anyway without asking any metadata source. Type the
title (what you searched for is filled in) and the author, and optionally a
series with the book's position in it, the format, and whether to search
indexers straight away (off by default, since a book like this is usually one
you already have the file for).

- **Author.** An author already in your library with that name is reused.
  Any other name becomes a new author with no metadata, unmonitored like any
  author Add Book brings in (see
  [Authors added with a book](#authors-added-with-a-book)). **Link metadata** on that author's page, or adding
  the real author with Add Author, connects it to a metadata source later and
  keeps its books.
- **Series.** The book joins the series of that title its author is already
  in, otherwise any series of that title in your library, so a story added to
  *The Horus Heresy* lands in the series the other books are in. If there is
  none, a new series is made.
- **Files.** A file already in your library that matches the title and author
  is attached right away, the same as for any added book, and the indexer
  search is then skipped. Otherwise import or hardlink the file as usual;
  Manual Import and **Fix match** find the book by its title.
- **Refreshes and imports leave it alone.** The book has no metadata source, so
  a metadata refresh never changes it, and when an author refresh finds a work
  with the same title it does not attach that record to your book or add a
  second copy. Its title is locked, so an Audiobookshelf or Calibre import that
  matches the book by title keeps the title you typed, and an Audiobookshelf
  import does not relink it to a provider record.
  Edit the book as usual to fill in the rest. To link it to a real record
  later, use **Re-bind** on the book page.

If the author already has a book with that exact title (ignoring case,
spacing and a bracketed suffix such as "(Unabridged)"), the add is refused with
a link to the existing one. A title with a subtitle, such as "Mistborn: Secret
History" beside "Mistborn", counts as a different book. The same title at a different position in the same
series counts as a different book.

#### Authors added with a book

When you add one book and Bindery does not have its author yet, the author is
created **unmonitored**. The search you ask for at add time still runs, but the
scheduled searches skip every book of an unmonitored author.

Turn on **Settings → Metadata Profiles → Library Defaults → Monitor authors
added with a book** to have those authors come in monitored, so a wanted book
that is not available yet keeps being searched. It is off by default and covers
Add Book, Add by hand and approved book requests.

It does not take in the rest of the author's books. Adding one book creates one
book, and an author created this way has **Monitor new items** set to *Don't add
them*, whatever the default for that setting says, so a metadata refresh adds
nothing either. To follow new releases, edit the author and choose *Follow
monitor mode*. The author's monitor mode then applies to what a refresh finds,
and with *All books* that includes the whole back catalogue, monitored and
searched. Pick *Future books only* if you want new releases alone.

The setting does not change authors you already have, the Add Author dialog, or
imports (Calibre, Audiobookshelf, Readarr, CSV, Goodreads, import lists,
library adoption and Manual Import's **Match all** proposals).

One part of Manual Import is covered. Picking **add from catalogue** on a folder
import row is an ordinary Add Book without the search on add. With the setting
on, a new author added that way is monitored and so is the book. If you then do
not import the file, the book stays wanted and a scheduled search can grab a
copy of it.

Two settings decide whether an author add stays a trickle or becomes a flood:

- **Monitor mode** (per author): *All books* (default), *Future books only*,
  *Latest only*, *None*, or *By series*. With the default, adding a prolific
  author monitors their entire back-catalogue, and every one of those books is
  a search target. If you only want new releases, pick *Future books only*;
  the global default lives in Settings → Metadata Profiles → Library Defaults
  → **Default monitor mode**.
- **Monitor new items** (per author): whether a later metadata refresh may add
  books it discovers at all. *Follow monitor mode* adds them and monitors them
  per the mode; *Don't add them* keeps the refresh to the books you already
  have. Library imports (Calibre, ABS) set *Don't add them* on the authors they
  create, because those catalogues are partial by design. The default for
  authors you add yourself lives in Settings → Metadata Profiles → Library
  Defaults → **Default for monitoring newly discovered books**. It only applies
  to authors added after you change it, and the Add Author dialog preselects it.

These two are independent, and monitor mode *None* is not a substitute for the
second one: it means "list the catalogue, monitor none of it", so a refresh
still adds the discovered books, just unmonitored. To stop them arriving at
all, set **Monitor new items** to *Don't add them*. Both settings can be
changed for many authors at once from Authors → select → **Set monitor mode**.

The Books page shows the **whole catalogue** — monitored or not. "Why are
there books here I never asked for?" is rule 2: unmonitored means "won't
grab", not "won't list". Open the author and select the ones you never want there, then
**Exclude** them; the Books page has Monitor, Unmonitor and Delete, but Exclude
lives on the author page.

To find the books in one language, open **Filters** on the Books page and pick
it under **Language**. The list names the languages your library actually
holds, most common first, with how many books are in each, and ends with **No
language** for books that have none. It combines with Status, Type, Monitored
and the search box. A book's language comes from the metadata source, from its
ebook file when the file is imported (or when a library scan attaches it to a
book that has no language), or from your own edit on the book page; edit a book
to correct one that is wrong.

## From Wanted to your library

**Search.** A scheduled sweep (default every 12 hours; interval in Settings → Schedules,
restart required) searches your indexers for every book on the
Wanted page and auto-grabs the best release. The **Auto-grab** toggle in
Settings → Metadata Profiles → Library Defaults turns grabbing off entirely if you prefer to grab by hand
from the Wanted page. It covers every path that can start a download: the
scheduled sweep, the searches an author add fires, a series fill, adding a
single book, adding from recommendations, a bulk **Search** action, a book's own
**Automatic search**, a book flipping to wanted, and the re-search after a
stalled download. A bulk **Search** refuses while the switch is off and says
which setting to change, keeping your selection; so does a book's
**Automatic search**. A single book's **Search** still runs, which
is how you search and grab by hand with grabbing off. Books are
still created and still marked wanted, so the Wanted page is complete when
you come back to it. Searches also fire when an author is added
("Auto-grab books on add") and when a book flips to wanted.

**Two search buttons on a book page.** They do different things, and for a
long time only the first one existed (#2668). **Search ebook indexers** (the
wording follows the book's media type) is interactive: it queries every
indexer, shows you the releases with their scores, and grabs nothing until you
press Grab. **Automatic search** is the sweep's own behaviour for this one
book: Bindery picks the best release itself, sends it to your download client,
and tells you to watch the Queue and History. Use the first when you want a
particular release or a particular format, the second when you just want the
book. Automatic search appears only while the book still needs a format it is
monitored for, because that is the point at which the automatic path has
something to look for; once every monitored format is on disk it would do
nothing, and the interactive button is the one that can still get you a
different copy.

Automatic search skips a format that already has a download in flight, the
same way the sweep does (#4257). That includes a download handed to an
external importer that no library scan has matched yet. The book page then
says nothing was searched. To get another copy anyway, grab a release from
**Search indexers**, or remove the download from the Queue and run
**Automatic search** again.

A bulk **Search** and a book's **Automatic search** also refuse when no
download client is enabled (#4656), because nothing they found could be
grabbed; the message points at Settings, Download Clients and your selection
is kept. The book page's interactive **Search indexers** still runs, so a
library without any download client can still look at releases. If a client
is enabled but none takes what the indexers returned (Usenet releases with
only a torrent client, or no client eligible for the book's format), the
search runs and **Automatic search** then says why nothing was grabbed. The
book page keeps watching the run for about a minute after you press the
button, so the message replaces "started" once the indexers have answered.

Each interactive result shows its indexer, size and grab count. Torrent
results also show seeders and peers when the indexer reports them, as Prowlarr
and Jackett do (#3819). Grabs is a lifetime download count, so a release with
many grabs can be dead today; seeders is the number to read when picking a
torrent by hand, and a release with 0 seeders is shown in red. Peers is
seeders plus leechers, as the indexer counts them. Usenet results, and torrent
indexers that leave the counts out, show neither.

Automatic search also reads seeders (#3953). A torrent its indexer reports with
0 seeders is never grabbed automatically, since nothing can finish it: Bindery
takes the next release instead, and if every candidate is dead it grabs nothing
and the book stays Wanted for a later search to find a seeded copy. A torrent
whose indexer does not report seeders is treated as unknown, not dead, and
usenet is unaffected. Seeders also break ties between otherwise similar
results, with a small capped bonus that never outweighs a better format or the
grab count. Interactive search still lists and grabs zero seeder releases by hand.

**Two language titles.** A translated book whose title is stored as
"translated / original", such as "El imperio final / The Final Empire", is
searched under the translated part only, because no release is named with
both. This applies when the title is exactly two parts joined by a spaced
slash and the book, or your metadata profile, names a language other than
English. An English bundle such as "Second Nature / One Summer" is searched
whole.

**Moving an indexer or Prowlarr to another address.** The API key is write-only, and a blank key field means keep the saved one. The exception is a change of URL: if you edit the URL of an indexer or a Prowlarr connection to a different server and do not type a new key in the same save, Bindery clears the saved key so it is never sent to the new address. Enter the key again. A trailing slash, capital letters in the host or an explicit default port do not count as a different address.

**Daily query limits.** A sweep searches every wanted book against every
enabled indexer back to back, so on a large library it can be thousands of
requests in one burst. Private trackers with a daily API allowance do not
appreciate that, and an allowance spent by Bindery is an allowance your other
services cannot use. Set a **Daily query limit** on the indexer in Settings →
Indexers and Bindery stops searching it once it has been sent that many requests
in the last 24 hours, then picks up again as the oldest ones fall out of the
window. Requests are counted in hourly blocks, so capacity returns an hour at a
time rather than all at once, and a block is released once it is a full hour
past the window: 1000 requests spent at 09:30 today free up at 10:00 tomorrow,
not 09:30. Erring that way means the limit binds slightly early rather than
slightly late, which is the safe direction when the allowance is not Bindery's
to overspend. Leave it blank for no limit, which is what every indexer starts
with. The number counts requests rather than books, because one book costs
between one and eight depending on how far the search has to fall back from a
structured query to a plain text one. The Indexers tab shows how much of the
limit is spent, a capped indexer is listed as skipped with the reason in the
search details panel, and the **Test** button is exempt so it still works when
you are trying to diagnose a quiet indexer. Raising the search interval is not
an alternative: it changes how often the burst happens, not how big one burst
is.

**Which books a sweep searches first.** The sweep works through the wanted
list starting with the books it has never searched, in title order, and then
the ones it searched longest ago. So when a daily query limit runs out part way
through, or Bindery restarts in the middle of a sweep, the next sweep carries
on with the books the last one did not reach, and a list too big for one day's
allowance is covered over several days instead of the first titles being
searched every time. A book counts as searched once its search has been sent
to at least one indexer, whether or not anything came back. A search that
every indexer skipped (the limit was spent, the indexer was resting after a
rate limit, or it is disabled) does not count, so that book keeps its place at
the front. Searching a book yourself, or adding one with auto-grab on, counts
too, so the sweep does not repeat a search you just ran. Browsing releases in
the interactive search does not. The order is one queue for the whole
instance: every user's wanted books take turns in it together.

**Rate limits.** When an indexer refuses a search because a request limit
was reached, whether as a Newznab "request limit reached" error or as an HTTP
429 from the host in front of it (Cloudflare's "error code: 1015"), Bindery
stops searching that indexer for the time the indexer asked for, or for an hour
when it gave no time. An indexer that limits again after that is left alone
for longer each time: three hours, then six, twelve and a day, and every search
it answers brings it back down a step. The Indexers tab shows a held indexer
with the time searches resume; editing the indexer clears the hold, and so does
a restart. A daily query limit stops the burst before the indexer has to refuse
it; the hold is what happens when it refuses anyway.

**Decision.** Each release is checked against your quality profile (allowed
formats), delay profile, blocklist and language filter. Size is not a
limit: it only counts toward the score that ranks the releases that pass. A
quality profile is two ordered lists, ebook formats and audiobook formats;
only ticked formats may be grabbed, and when more than one ticked format is
found the one nearest the top of its list wins, on the scheduled sweep and on
the book page alike.
On indexers marked *freeleech only*, non-freeleech releases are not discarded
— they are parked as **pending** for manual approval.
Pending releases are kept per book, so when two books want the same release
(the same work under two author rows, or two accounts with their own copy) each
book lists it as its own pending entry. When another book's download already
holds the best approved release, the scheduled search passes it over and grabs
the next approved one instead of giving up on the book. A book's pending entry
for a release another book has since imported is removed on the next search,
since it can no longer be grabbed for that book.

**Quality profiles.** Settings → Quality Profiles. Each profile holds an
ebook list and an audiobook list, numbered from the top, and top is best.
Tick a format to allow it and untick it to refuse it; an unticked format is
never grabbed and never counts in the ranking, wherever it sits. Move a format up or down to change
which one Bindery prefers. A release that carries several formats, such as
"azw3 epub", counts as the best ticked one it carries. When a book ends up with
several ebook files, the one served and offered over OPDS is chosen in a fixed
order, EPUB, KEPUB, AZW3, MOBI, PDF and then the rest, and every file is kept. A list with nothing in
it means the profile has no opinion on that kind: any format of that kind is
accepted and ranked by the built in order, which is azw3, epub, mobi and azw,
pdf, rtf, txt for ebooks, and flac, m4b, m4a, mp3 for audiobooks. That same
built in order ranks every search for an author with no quality profile at
all. A list with entries but nothing ticked means nothing of that kind is
grabbed for the author. Profiles made
before this rule existed were reversed once on upgrade, so a profile you
never reordered now reads best first and prefers what it always did.

**Authors with no quality profile accept every format.** An author whose
quality profile is *None* has no format filter at all: a release in any
format can be grabbed for them, and a download in any format is imported, a
PDF included. The Add Author dialog and Edit Author both offer *None (accepts
every format)* and show it when that is the author's real state. Earlier
versions of the dialog sent no profile, so authors added from the UI had none, and
Edit Author showed the first profile as if it were selected (#3831).

**Default quality profile for new authors.** Settings → Quality Profiles,
above the profile list. Every author added without a choice gets it: by adding
a book, from a series fill, the ABS, Calibre, CSV, Readarr and Goodreads
imports, Hardcover list sync when the list sets no profile of its own, and the
Add Author and request approval dialogs when you leave their picker alone.
Those pickers show the default, or *None* when there is no default, and only
send a profile when you change them. Leaving the picker alone on an author
that is already in your library keeps the profile it has. Empty means *None*.
If the profile it names is deleted, new authors get none until you pick
another. If the default profile has upgrades on, authors created by an ABS or
Calibre import join the upgrade sweep straight away.

**Authors that already have no profile.** When some authors have no quality
profile the same section says how many and offers to give them one: pick a
profile, press **Apply** and confirm. It covers every author in the library
with no profile, whichever account added it, including authors added by
approving someone's request. Authors that have one keep it. Nothing does this
on its own, so check this notice after upgrading.

**Audiobook narrator and edition preferences.** A quality profile can also
prefer narrators and an edition type for audiobooks (#1358). Both are off
unless you set them, and a profile that sets neither ranks and grabs exactly as
before. Preferred narrators are one name per line, best first; a release ranks
higher when its title says "read by", "narrated by" or "performed by" one of
them, or names one as "NAME (narrator)", written the same way. The audiobook edition setting is Prefer unabridged, which ranks
releases that say unabridged above ones that do not say and ones that say
abridged below, or Reject abridged, which refuses a release that says abridged.
A release whose title does not say is never rejected, because a missing word is
not evidence the recording is cut. Interactive search shows the edition type
and narrator it found in a release name, and the book page shows the narrators
and edition type of its audiobook edition when Audiobookshelf supplied them.

**Multi-book packs are not auto-grabbed.** A download is linked to exactly
one book, and the importer works out one destination folder from it, so there
is no correct way to import a release that is several books: everything in it
would land in one book's folder. Automatic selection therefore skips releases
that name themselves as a pack — an explicit range like `Books 1-4`, a box
set, an omnibus, a "complete series". They still appear in interactive search
so you can see them, and if you grab one by hand the import is blocked with an
explanation rather than run. To take a pack, point **Import → From a folder** at the
finished download and place each book's files against the right book record.
A release that is not named as a pack can still hold several books. The name
check cannot see that, but the content check on the finished download can (see
below).

A release is only judged a pack on wording that single books do not use about
themselves. `Part 1-2` is left alone, because that is how one long audiobook
is split, and so is `Trilogy`, because real single books are subtitled "Book
III of the X Trilogy". A bare `series` or `collection` is left alone too, but
the shapes only a pack uses are caught: `Foundation series by Isaac Asimov`
when only pack or format words (EPUB, `7 Books`, `Full Series`, `eBook Pack`,
`Kindle Edition`, `Updated 2021`) or a list of two or more commas or three
titles joined by `and` follow the author, a range after the series word such
as `Discworld Series 1-41`, `Series (1-7)` or `Series - Isaac Asimov 1-7`, a bracketed count of two or more such as
`(11 Books)`, `Books Collection` (plural only), `Series Pack` and `Saga eBooks`.
A single title after the author names one book and is not a pack: `Discworld
Series by Terry Pratchett - Guards! Guards!`, `Series by C.S. Lewis, The
Magician's Nephew`, `Series by Pierce Brown, Book 1`, `[1 Book]`, a spaced
`Series 1 - 2`. If the book you are tracking is
itself a bundle (a box set as one record), matching packs are allowed for it.

A pack whose name gives no sign of it can still be grabbed. When a download
holds several ebook files of one format, the one whose file name or EPUB title
is closest to the book is imported, and so is the one an external drop folder
receives, in both its flat and templated layouts. A file is only moved ahead of
the one that would have gone first when its name or title clearly matches the
book, for example `Wheel of Time 01 - The Eye of the World` for the book `The
Eye of the World`; names that say nothing keep the order they have on disk. An ebook file under 4 KiB in a download, such as the notes or link
`.txt` a release ships beside the book, is not imported as a second format. A
download that holds nothing else is blocked, whether the import is managed or
goes to an external drop folder, and Manual Import places a file that small if
it really is the book, in either mode. A manual import of such a file for a
book set to both formats is still held for its sibling and released with it. Audiobook tracks are never judged by size.

**Grab.** Torznab (torrent) indexers route to your torrent client, Newznab
(usenet) to your NZB client — which is why the client's protocol must match
the indexer, and why the category (default `books`) must already exist in the
client. Bindery fetches the .torrent/NZB itself and hands it over.

**Pinning an indexer to a download client.** Settings → Indexers has a
**Download client** dropdown on every indexer. Leave it on *Default* and
nothing changes: Bindery picks the client by protocol, priority and media type
as before. Pick a client and every grab from that indexer goes to that client,
whether it came from the scheduled search, the search page, the Pending tab, or
Retry download on the Queue. This is how you keep a private tracker's torrents
on a separate qBittorrent (its own VPN, port or seeding policy) from your public
one. The list shows only enabled clients of the indexer's protocol, and saving a
pin to a client of the other protocol is refused.

* **A pin wins over everything else.** It overrides the client's priority and
  its media type or category routing: an audiobook from a pinned indexer goes to
  the pinned client even if another client has an audiobook category.
* **There is no fallback.** If the pinned client is disabled, missing or of the
  wrong protocol, or does not answer, the grab fails with a message naming the
  indexer (and the client too, if you are an admin), and nothing is sent to any
  other client. A scheduled search skips that indexer's releases, still grabs
  from your other indexers, and records the failure in History once a day per
  book and indexer. The indexer's row in Settings shows an amber warning while
  its pinned client is disabled, missing or the wrong protocol. Enable the
  client or pick another one and the next grab goes through. A grab with no
  indexer id (an API caller) is tied to its indexer by the release URL's host;
  see the troubleshooting page for the limits.
* **A pinned client cannot be deleted.** Deleting a download client that an
  indexer is pinned to is refused (HTTP 409) with the indexer names. Choose
  another client for those indexers, or set them back to *Default*, first.
  Disabling the client is allowed.
* **A Prowlarr sync keeps the pin.** It is local configuration like priority and
  the seed limits.

**Seeding limits.** A torrent indexer can carry its own seeding rules in
Settings → Indexers, so a private tracker's minimum is met without changing the
client's global rules for everything else. **Seed ratio** stops seeding at that
upload ratio (or never, with *Unlimited*). **Seed time** stops seeding after
that many minutes in total, and **Inactive seed time** after that many minutes
without uploading. Leave a field blank to keep the client's own rule. They are
applied to each torrent as it is grabbed, so changing them affects later grabs,
not torrents already in the client. Indexers synced from Prowlarr pick up
Prowlarr's per indexer seed ratio and seed time until you edit them yourself;
Prowlarr has no inactive seed time. Not every client can hold every limit per
torrent, and a limit the client cannot take is skipped (with a debug log line)
rather than approximated:

| Client | Seed ratio | Seed time | Inactive seed time |
|---|---|---|---|
| qBittorrent | yes | yes | yes, 4.6 or later |
| Transmission | yes | no | yes |
| Deluge | yes | no | no |
| rTorrent | no | no | no |

Usenet clients have no seeding, so the limits do nothing there.

**Import.** When the client reports the job complete, Bindery matches it to
the book, places the file per your import mode and naming template, and marks
the book **In library**. Ebooks land under the author's root folder (falling
back to the default root folder, then `BINDERY_LIBRARY_DIR`); audiobooks have
their own chain (the author's audiobook root folder, then the default audiobook
root folder, then `BINDERY_AUDIOBOOK_DIR`). Both defaults are set under
Settings > Root Folders, and the Add Author dialog preselects them.
Every author added through the UI gets a root folder written on the author
itself, seeded from the default you set in Settings, so changing that default
later moves only authors you have not created yet. In 1.32.1 and earlier the
dialog seeded from the first root folder in the list instead of from the
setting, which made the setting unreachable for authors added that way (#2166);
correct one from the author's own edit dialog.

**Jellyfin, Emby and Plex refresh.** Settings, Media Servers lists the servers
Bindery asks to rescan after an import, so a new book shows up without waiting
for the server's own schedule. Add one entry per server: a name, the type, the
base URL, and a token (a Jellyfin or Emby API key made in the server's
dashboard under API Keys, or a Plex token). For Plex you can also give a library
section number, otherwise every section is refreshed. Test makes one
authenticated read and refreshes nothing. After an ebook or audiobook import
each enabled server gets one full library refresh, and a batch of imports within
30 seconds shares one refresh. Bindery does not wait for the refresh, and a
server that is down or rejects the token never fails or slows an import; the
reason is in the log, without the token. The token is stored in plain text in Bindery's
database, the same way the Audiobookshelf key is, so a backup of the database
carries it. It is never shown again (the field reads configured, leave blank to
keep), and changing a server's URL requires entering the token again. Only an
admin can see or change these entries. Bindery does not follow redirects from
a media server (the token would travel with it), so use the address the server
answers on directly, and put no username or password in the URL. Addresses on link-local or cloud
metadata ranges are refused. The refresh covers the whole library: Bindery does
not translate paths, so it cannot ask a server to look at one folder. Jellyfin
refresh was checked against its published API description. Emby and Plex follow
their documented APIs and were not run against a live server for this release,
so tell us if one of them answers differently.

After import, Bindery fans out to whatever integrations you enabled: Calibre,
a CWA ingest folder, Grimmory's BookDrop, an Audiobookshelf library scan,
a Jellyfin, Emby or Plex library refresh, webhooks. The three ways of reaching Calibre or CWA are easy to mix up; the
[Calibre integration guide](Calibre-Integration-Wiki.md) tells them apart.

**A locked book language is allowed for that book.** When you change a book's
language in the edit dialog the value is locked, and every search for that book
(interactive, automatic, bulk and series fill) allows it on top of the languages
on the author's metadata profile, or on top of English when the profile allows
any language and the preferred search language is English. The import check
below does the same. The lock only adds: releases in the profile's languages are
still accepted, and a release tagged with one of them ranks level with one tagged
with the locked language, so automatic search can still take it. To be sure of
the translated edition, pick it in the book's interactive search. A language
filled in by a metadata provider, never edited by you, changes nothing, and a
profile that allows any language stays that way.

**The release name's language is read at search time.** Bindery looks for a
language name or a local word like "Hörbuch" as a whole word in the release
name, and also at the edge of a name joined to another word by capital
letters, so `Dungeon Crawler Carl_EspañolNeutro m4b` counts as Spanish. Bare
two letter codes ("it", "de", "no") are only read in the scene suffix of a
name, never inside a joined word, because they are ordinary words too. A
joined name whose first or last part is a language word (for example
`DutchOven` or `FrenchPress`) is treated like its spaced form, so an English
only profile drops those as well. A name whose accented letters arrived garbled
(`UngekÃ¼rzt` for `Ungekürzt`) is read as the word it was.

**The indexer's language attribute is read when the name says nothing.** Some
indexers send a `language` attribute with each result. When the release name
carries no language tag, no word or code for an allowed language (`[GER]`,
`(EN)`), and the attribute names exactly one language outside the profile other
than English, the release is dropped, and interactive search lists it under
**Filtered** with the language the indexer reported. An empty, unknown or multi
language value (`English, German`, `Multi`) never drops anything, nor does an
attribute saying `English` (feeds stamp it by default) or an indexer that sends
no attribute. The attribute only filters; it does
not change ranking.

**A profile that restricts languages also prefers them.** The filter above can
only reject a release that is tagged with a language the profile does not
allow; an untagged release always passes. So that the untagged English file
does not beat the tagged German ones for a German library, a release whose name
is tagged with an allowed language is ranked well above an untagged one, enough
to outweigh a better format and a RETAIL tag. A release with no detectable
language ranks as before, and only a profile that allows any language ranks
exactly as before. The default profile allows English, so on a default install
a release tagged English now beats an untagged one of a better format. An exact
ASIN or ISBN match still outranks a language only match. The ISBN is the
selected edition's; with none selected it comes from an edition in the book's
own language, or else one with no language recorded, never from a translation
unless the book's own language is not known. The wanted book's own title and
author never count as a tag, so a German book called "English Lessons" is not
read as English. The order of the languages in the profile makes no difference:
every allowed language counts the same. A tag Bindery does not recognise, such
as a bare `DE` placed before the format word (`Title.DE.2020.ABook.MP3-GRP`),
is not seen by the filter or by this preference.

**The file's language is checked at import.** The language filter at grab
time can only read the release name and the indexer's attribute, so a release
that says its language in neither gets through it. When the download arrives, Bindery reads the
language the ebook declares (an EPUB's `dc:language`, or the language a MOBI,
AZW or AZW3 file records in its header) and compares it with the
languages the book may be in: the allowed languages on the author's metadata
profile, or, when that profile allows any language, the preferred search
language if it is set to English. That is the same rule the release name was
held to, so a file is never judged more strictly than its name would have
been.

- **The file is in an allowed language**, declares no language, or declares
  one that is not a specific language (`und`, `mul`): it imports as normal.
  Every language an EPUB declares counts, so a bilingual edition tagged
  French and English is allowed under an English profile. Region tags are
  ignored, so `en-US` and `en_GB` count as English, Bokmål and Nynorsk (`nb`,
  `nob`, `nn`, `nno`) count as Norwegian, and `cmn` and `yue` count as
  Chinese. Every two letter ISO 639-1 code is recognised, including the
  withdrawn `iw`, `in` and `ji`, which count as Hebrew, Indonesian and
  Yiddish.
- **The release holds EPUBs in both allowed and disallowed languages**: the
  allowed ones are imported and the others are left out, the same way a
  disallowed format inside a release is left out. An EPUB that declares no
  language, or `und` or `mul`, is imported alongside them. Next to a
  disallowed EPUB with nothing in an allowed language, though, it does not
  save the release: it is most likely the same edition with its metadata
  stripped, so the release is rejected as below.
- **Every file is in a language the profile does not allow**: the release is
  treated as the wrong release. Nothing is placed, the Queue row is blocked
  with a message naming both languages ("file declares Swedish (swe), but the
  metadata profile "Standard" allows only English (eng)"), the release is
  added to the Blocklist so the next search picks a different one, and the
  book stays Wanted. The failure is in History and is sent to your webhooks
  like any other failed import.
- **The profile allows any language** (and the preferred search language is
  not English): nothing is rejected. When the file's language differs from
  the book's, the book is relabelled to the file's language and History
  records a "language corrected" row, because the file on disk is the edition
  you actually have.

To keep a rejected file anyway, use **Match to book** on the Queue row, or
import it through **Import → From a folder**. A manual import is your own
choice and is never refused for its language. If you locked a book's language
by editing it, a file in that language is accepted for that book even when the
profile does not allow it, as it is at search time. Only downloads are checked: a library scan,
adopting files already in your library, and books imported before this check
existed are left alone. With the import mode set to **External**, Bindery
hands the download to your other tool without opening its files, so nothing
is checked there either.

**Audiobooks are checked too, from their tags.** Audio files rarely say what
language they are in, so this check only acts on a file that does. Bindery
reads the language an ID3 `TLAN` frame, a `TXXX` frame described as `LANGUAGE`,
an MP4 freeform `LANGUAGE` atom (m4b, m4a) or a Vorbis `LANGUAGE` comment
(FLAC, Ogg, Opus) declares, and compares it with the same allowed languages as
above, spelled any way you like (`spa`, `es`, `Spanish`, `es-MX`). A file with
no language tag, or one that is not a specific language, says nothing and never
causes a rejection. When the tracks disagree the majority of the tracks that
declare a language decides, so one mistagged track does not block a release; a
tie imports. When most of them are in a language the profile does not allow, the
release is rejected exactly as an EPUB is: nothing is placed, the release goes
on the Blocklist and the book stays Wanted. Manual import and **Match to book**
are never refused. There is no separate setting for this; it follows the
allowed languages on the metadata profile, and a profile that allows any
language checks nothing.

**Deleting a metadata profile.** A profile that authors still use cannot be
deleted: Settings → Metadata Profiles tells you how many authors use it. Move
those authors to another profile first (the API can do both in one step with
`moveAuthorsTo`). **Settings → Metadata Profiles → Default metadata profile for
new authors** picks the profile every new author gets, including authors added
through Add Book, imports and list syncs; empty means the first profile that
exists. If an author's profile is missing anyway, for example after an older
version deleted it, search, import, catalogue sync and reconcile all use that
default instead of each doing something different, the author page says so, and
upgrading repoints such authors at the default once.

**The file's own title and author are checked at import (ebooks).** The release
name can say one book while the EPUB inside is another, and without a check that
file imports under the wrong book and the book is never searched for again. When
a download tied to a wanted book finishes, Bindery reads the EPUB's `dc:title`
and every `dc:creator` regardless of role (on Kindle files, `EXTH 503` and
every `EXTH 100` entry) and compares them with the book. Only a definite
mismatch blocks: the title does not match **and** the author does not match,
the title matches while every real creator named in the file is someone other
than the wanted author, or the title is another book by the same author (see
below).

A title matches when, after case, accents, punctuation, a leading article and
`&` against `and` are set aside, it equals the book's title or one of its
variants: the title with a trailing series suffix such as `, Book 11` or
`: Alex Cross, Book 11` removed, the main title before a `: subtitle`, and the
subtitle itself when it is at least two meaningful words and does not end in a
generic word such as novel or adventure (so `The Final Empire` matches `Mistborn:
The Final Empire`). It also matches when the book's title sits inside the file's
title as whole words (`Mary, Mary` inside `Mary, Mary: Alex Cross, Book 11`), and,
for ebooks, when a file title of two or more words sits inside the book's title.
A few spellings are treated as equal: `Dr`, `Mr`, `Mrs` and `St` against Doctor,
Mister, Missus and Saint, hyphens and apostrophes left out (`Hitch-Hiker's` and
`Hitchhiker's`), and spelled numbers against digits (`Slaughterhouse Five` and
`Slaughterhouse 5`, `Twenty Thousand Leagues` and `20,000 Leagues`). Bindery does
not try to equate `Philosopher's Stone` with `Sorcerer's Stone` or `1984` with
`Nineteen Eighty-Four`.

An author matches when any of the file's `dc:creator` (or Kindle `EXTH 100`)
entries names the book's author or one of its known aliases, regardless of
creator role or author order, so co-authored, edited, and illustrated editions
pass. A pen name or house name works through the alias list, so "Franklin W.
Dixon" counts as Leslie McFarlane once that alias is on the author. When the
file's title agrees with the wanted book, local or transliterated author
spellings (`Lev Tolstoj`, `Lew Tolstoi`, `Dostojewski, Fjodor`, `Dostoyevsky,
Fyodor Mikhailovich`, `Joerg Mueller` for `Jörg Müller`), spacing and
apostrophe variants (`Ursula LeGuin` for `Ursula K. Le Guin`, `Flannery
OConnor` for `Flannery O'Connor`, `Don De Lillo` for `Don DeLillo`), and
dropped middle initials also match. When Bindery is unsure on a matching title
(a translated given name with a matching surname, a looser long-surname
transliteration, or a creator that looks like a publisher or imprint such as
`Ace Books`, `Gollancz`, or `Standard Ebooks`), it marks the finding
`uncertain` and only warns, even in `block` mode or on Soulseek (except on an upgrade, where any finding refuses
the download). A file whose title matches while naming only
unrelated real authors (such as Eugene Burdick's *Fail-Safe* grabbed for Marc
Cameron's *Fail Safe*) is flagged as a definite mismatch.
A creator that names nobody is read as no creator at all, so it can never
disagree: `Unknown`, `Anonymous`, `Various`, `calibre`, `Project Gutenberg`, or
anything containing an `@` (and corporate publishers such as `Penguin Group` or
`Scholastic Inc.` on mismatched titles). A file with no title or no real
creator never counts as a same-title author mismatch, and neither does a
comparison across scripts: if one side has no Latin letters and the other does
(a Russian, Japanese, Hebrew, Arabic or Chinese edition of a book the catalogue
holds in Latin letters), that title or author cannot disagree. Two non-Latin
texts are still compared with each other. A file whose title differs but whose
author agrees is imported, with one exception: when the file's title is clearly
a different work than the wanted book and is also the title of another book in
that author's catalogue in Bindery. Take the wanted `Hawk` and a file titled
`City of the Dead: A Maximum Ride Novel` by `James Patterson, Mindy McGinnis`,
with `City of the Dead` among the author's books. The file's creator must name
the author, so a missing or placeholder creator never triggers this.

How Bindery treats it depends on how sure it is. When the other book sits at a
different position in a series the wanted book is also in (`Hawk` is book 1 and
`City of the Dead` book 2), the file is a mismatch like any other, and `block`
mode refuses it. When nothing but the titles says they are different books, the
catalogue may simply hold two editions of one work as separate rows (a book under
its UK and its US title), so Bindery only notes it: the `contentCheck` object
carries `uncertain: true`, the file imports, and `block` mode does not refuse it.
Two rows that share an id (an ASIN, a provider id), name each other as the
original title or are at the same series position are
treated as editions and say nothing. A translated or alternate title that the
catalogue does not hold as a separate book, a subtitle, a series prefix or
suffix and a numbered volume of the same work are not mismatches either.

Positions compare as numbers, so `1`, `1.0` and `01` are one position, and a
position that is a range (`1-3`, an omnibus) or not a number counts as unknown,
never as different. A release is only noted rather than refused when every
mismatched file is uncertain; one definite mismatch makes the release definite.
The residual risk is bad provider data: if a provider gives two editions of one
book different positions in one series, Bindery reads them as two books and
`block` mode can refuse the right file. **Match to book** keeps it.

One limit: a sequel whose title extends the wanted one (`Dune Messiah` for
`Dune`) is not detected from the title alone, because the wanted title sits
inside it as whole words and counts as a match.

A wanted box set or omnibus is not compared. If a release holds several EPUBs, it is flagged
only when every one that could be read is a definite mismatch. In `block` mode, when
some of the EPUBs are another book and at least one is not, the release is kept but
the other books are never placed: they stay in the download folder, the log names
each one, and the History row carries a `contentCheck` object with `skippedFiles`.
A file the check positively recognises as the book is placed before any other file.
A file that is only probably another book, because its title is another book of the
same author in your catalogue but no series positions prove it (a German `Die Tribute
von Panem` beside `Catching Fire` for a book with no series links), is left out the same
way when another file of the release is not suspected at all. When every file is
suspected, or the only file is, the release is noted and imported as before, because
without series positions a duplicate row of the wanted book looks the same as the next
book. Add the series to the book to make that case refuse. A release that holds an
unrelated EPUB beside a PDF, comic archive (CBZ, CBR), FB2, DjVu or LIT file is kept
in `block` mode only when that file's NAME is the book's full title, apart from a year, the author's surname and a leading article. The check
cannot open those formats, so the name is all it has, and the rule is strict. From the
file name Bindery takes out the author's name (in either order, `Last, First`, or a
bare surname at either end), words such as `pdf`, `ebook`, `retail`, `scan`, `ocr`,
`edition` and `by`, a year (unless the title itself has a year in it) and punctuation.
What is left must equal the book's FULL title or its FULL original title, ignoring
case, accents, punctuation and a leading `The`, `A` or `An`. Nothing is taken out of
the title: no subtitle shortcut, no bracket stripping. So `Dune.pdf` and `Frank
Herbert - Dune (1965).pdf` keep the release for `Dune`, `1984.pdf` for `1984`, and
`Mistborn The Final Empire.pdf` for `Mistborn: The Final Empire`. These do not, and the
release is blocked as before: `Dune Messiah.pdf` and `Dune.pdf` for `Dune: House
Atreides`, `The Hunger Games.pdf` for `The Hunger Games: Catching Fire`, `Mistborn.pdf`
for `Mistborn: The Hero of Ages`, `Berserk.pdf` for `Berserk (Vol. 1)` or `(Vol. 2)`,
`Hunger Games Trilogy.pdf`, `Harry Potter and the Prisoner of Azkaban.pdf` for
`Chamber of Secrets`, `A Court of Wings and Ruin.pdf` for `A Court of Mist and Fury`,
`Count Zero.pdf` for `Neuromancer`, and `The Sea.pdf` for `By the Sea`. A title that has
a noise word in it (`By the Sea`, `The Scan`, `Limited Edition`) never matches by name.
Wrong PDFs that can still import, because the contents are never read: a file named
exactly like the full title for a different edition or a different book with the same
title (a bare `Emma.pdf`, `Persuasion.pdf`, `Ulysses.pdf`, `Atonement.pdf` or
`Matilda.pdf`, whatever the author), `Dune - Herbert.pdf` for Frank Herbert's `Dune`
when the book is Brian Herbert's (a bare surname cannot tell two Herberts apart), a
different year (`Dune 2021.pdf`, `Matilda 1996.pdf`) because a
year is ignored, and `A Man.pdf` for `Man` or `Stand.pdf` for `The Stand` because a
leading article is ignored. Right PDFs that stay blocked: a book whose title is the
author's surname (`Stephen King - King.pdf` for `King`, `Harper Lee.pdf` for `Lee`), a
year in the name when the title already has one (`George Orwell - 1984 (1949).pdf` for
`1984`), a title with a noise word in it, a US or UK edition name that is not the
title or original title on record (the other title of Harry Potter's first book), and
any name that is not the full title: `Mistborn.pdf` for a subtitled title, `The Hunger
Games (Book 1).pdf`, `Chamber of Secrets.pdf` for `Harry Potter and the Chamber of
Secrets`, `ACOTAR.pdf`, an ISBN, a translated title with no original title on record,
or a title that is nothing but punctuation. **Match to book** or setting the check to
Warn imports it. A sole unread file is not trusted on the release name alone,
because a release grabbed for a book nearly always carries that book's name. An unread
file never causes a probable sibling EPUB to be left out; only a readable EPUB that is
not suspected does. A plain text or RTF file
does not count, so an unrelated EPUB beside a readme is still refused.
If the files that are left are all disallowed by the language or format settings, the
download is blocked with a message and every file stays in the download folder.
A creator that names nobody (`.`, `-`, `Unknown`, `Various`, initials or
punctuation only) does not count as an author that agrees. When a file has such a
creator and a title sharing no word of four letters or more with the book's title or
original title, it is a definite mismatch. A file with no creator at all, a title
that shares a word with the book (a variant or subtitle), or a creator who matches
the author is unaffected, so a translated title by the right author still imports.
The remaining risk is a translated title with a placeholder creator, which `block`
mode now refuses; **Match to book** keeps it. A release with more
than 20 EPUBs is not judged (a verdict on a prefix could condemn the right book),
and the `contentCheck` note says `truncated`. The object lists at most 10
mismatches and says how many more there were.

What happens next is set by **Check ebook contents** under Settings,
File Naming (`import.ebook.content_check`, admin only):

- **Warn** (the default): the file imports as before, and the History row and the
  `bookImported` webhook carry a `contentCheck` object with the file's title and
  author and the book they were compared with. The History row shows it under
  the title.
- **Block**: the release is refused the way a wrong language is. Nothing is
  placed, the Queue row is blocked with a message naming what the file says and
  what was wanted, the release is added to the Blocklist and the book stays
  Wanted. **Match to book** on the Queue row, or **Import, From a folder**, keeps
  the file anyway and skips the check; **Retry import** runs it again.
- **Off**: the check does not run and no file is opened for it.

In External import mode with a drop folder the same check runs before the file is
placed in the drop folder, with the same Warn and Block behaviour. With no drop
folder nothing is placed and it does not run.

Block is opt in because a wrongly refused download costs more than a missed
mismatch. The check only runs for downloads Bindery grabbed for a book. A library
scan, manual import, **Match to book** and a download matched to its book from
the file's own metadata are never checked, and only EPUB and Kindle files (MOBI,
AZW, AZW3) are read. Bindery does not
read the book's text and does not write anything into the file.

**The files' audio tags are checked at import (audiobooks).** An audiobook
download is imported whole under the book it was grabbed for, so a release named
for the right book that also holds the tracks of other books (the next volume,
or another title by the same author) used to import all of them. When the
download finishes, Bindery reads the tags of its audio files, once, and works
out which book each file says it belongs to: its album tag, or, only when a file
has no album, its track title, and then only when at least two files share it,
so unique chapter names are never taken for other books. Titles such as
`Chapter 12`, `Track 03`, a bare number, `Prologue`, `Credits`, and promo
material (`Excerpt from ...`, preview, sample, bonus, interview, `Also by`,
teaser, trailer) say nothing about the book and are ignored, and so is a file
with no usable title. An album that is a placeholder (`Unknown Album`, `Unknown`,
`Untitled`), a publisher credit (`Audible`, `Audible Studios`, `Audiobook`,
`Blackstone Audio` and a few others), a web address or domain name, the file's own
artist, album artist or composer tag (a narrator filed as the album), or written
in a script with no Latin letters when the book's title has Latin letters, is
also no usable title.

A file supports the book when its title matches the book's title the way an
ebook's does (see above: series suffix, subtitle, a subtitle of two or more words
that is not a generic label, `(Volume 1)` style qualifier, leading article, `&`
against `and`, case, accents, `Dr` against `Doctor`, spelled numbers against
digits) or contains it as whole words, so a short title like `Dune` is supported
by `Dune Messiah`. For `Mistborn: The Final Empire` both `Mistborn: The Final
Empire` and `The Final Empire` support the book. A file that carries another
volume of the same series (`NYPD Red 4` for `NYPD Red 3`) does not.

The download is flagged when either of these holds:

- at least two files do not support the book, those files are at least 5 percent
  of the tracks read, and either at least one file does support it or at least
  two different other titles appear;
- at least two files carry another volume of the book's own series, and they are
  at least 5 percent of the tracks read.

The 5 percent floor means two bonus files or two series intro files in a folder of
sixty do not flag it. A download where every file carries one other title is not
flagged, because that is what a translated or retitled edition looks like; the
`contentCheck` object then carries `retitled` with the title and the number of
files, in `warn` and in `block` mode alike, and History shows a single quiet line.
Nothing is blocked and no message changes. A wanted box set, omnibus, anthology,
trilogy, duology, quartet, series or saga title, `Short Stories`, `Collected ...`,
`Complete Works` or `Complete Chronicles` style titles, `The Complete` plus two or
three words (`The Complete Sherlock Holmes`), `X Y Collection` (`Harry Potter
Collection`), `Treasury of Fairy Tales`, `The Best of <the author's name>` (`The Best
of Poe` by Edgar Allan Poe), a counted set such as `Four Novels` and a numeric range
such as `Harry Potter 1-7` is not compared. Ordinary titles that merely contain the
words complete, collection or best of (`The Complete Maus`, `The Best of Me`, `A
Collection of Curses`) are compared. At most 500 files are read, spread across the folder, and the whole
check has a 30 second budget: if reading runs out of time the check fails open,
the audiobook imports, and the `contentCheck` object says `truncated: true`.

The setting is **Check audiobook contents** next to the ebook one
(`import.audiobook.content_check`, admin only) and works the same way:

- **Warn** (the default): the audiobook imports as before, and the History row
  and the `bookImported` webhook carry a `contentCheck` object with the number
  of tracks read, how many support the book, and the other books found with how
  many files each (up to ten).
- **Block**: the download is blocked with a message such as `the files contain
  Corralled (9), Coming Home to Myself (8), but the book is "Chase" (2 of 19
  tracks match)`, the release is blocklisted, nothing is attached and the book
  stays Wanted. **Match to book** or manual import keeps the folder anyway and
  skips the check, and **Retry import** runs it again.
- **Off**: no tag is read.

In External import mode with a drop folder this check, and the audiobook language
check, run before the audiobook is placed in the drop folder, with the same
behaviour.

Like the ebook check it applies only to downloads grabbed for a book, never to
a library scan, manual import or **Match to book**, and it does not change the
files or their tags.

If the library app downstream reads sidecar metadata, turn on **Write a
metadata.opf sidecar** in Settings → File Naming (off by default). Bindery then
writes a Calibre style `metadata.opf` next to each imported ebook and
audiobook with its own title, author, series and identifiers. The book file
itself is never modified.

Reorganize also refreshes the sidecar, for every book it touches: one it moves
and one that is already in the right place (#4008, #4034), so a library gets
consistent sidecars without renaming anything. It only
writes a `metadata.opf` that is missing or that Bindery wrote itself (new files
carry a `bindery:generator` marker). A `metadata.opf` from Calibre,
Audiobookshelf or a hand edit is left alone and counted as skipped, and a file
that is already up to date is not rewritten. A folder that holds more than one book (a flat
template such as `{Author}/{Title}.{ext}`) gets no sidecar, since one file cannot
describe two books, and a `metadata.opf` that is a symlink is never replaced.
When Reorganize finds a folder is shared and it holds a `metadata.opf` that
Bindery wrote earlier, it removes that stale file. Formats in External import mode
are skipped, unless Reorganize also moves the file after you confirm. A write that fails, say on a read only mount, is reported for that
book and the run carries on. Imports still replace an existing sidecar.

**Queue and History.** The Queue page shows live downloads and, importantly,
the recovery actions: **Retry import** (after fixing a path remap), **Retry
download** on a row that failed before its files arrived (this re-sends the same
release, it does not search for a different one), **Match to
book** (attach a failed import to the right book and import it from disk), and
per-row error detail. An `imported` row leaves the Queue after 7 days (it stays on History), failed and blocked rows stay until you deal with them, and Bindery deletes finished download rows older than `BINDERY_DOWNLOAD_RETENTION_DAYS` (90 by default, `0` keeps them). Once a row is trimmed, Bindery no longer remembers that exact release was grabbed, so if you later delete the file and the book is wanted again, the same release can be grabbed again. Tick rows for **Retry selected**, or use **Retry all
failed** to cover every failed row at once. If a download client does not answer
in time the page says so above the list, so a short Queue is never mistaken for
lost downloads. The chips above the list filter by state, each with a count:
**All**, **Active** (everything that has not failed), **Downloading**,
**Importing**, **Held** (parked for pair gating), **Handed off** (waiting on your
External import tool), **Needs attention** (an import that failed or is blocked
and waits for Match to book or Retry import) and **Failed**. A state chip with
nothing in it is hidden. Failed also holds the rows Needs attention shows, plus
downloads that never produced a file. The chosen chip is kept in the address
(`/queue?view=held`), and the older `?view=active` and `?view=failed` links work
as before. A **Handed off** row has a **Scan library** button (admins only): it runs the same library scan as Settings, which picks up the file your External import tool placed in your library, and the book then shows as owned. When a scan matches a file that arrived after the hand off to the same book and format, the row moves to imported on its own and History records **Book imported**. A row stays under Handed off until you use **Remove** on it when the scan cannot be sure: the grab recorded no format (a manual import, or a grab that did not know it), the matched file was already there before the hand off, something other than a library scan attached the file, or the download was handed off before this behaviour was added. The scan covers the whole library, since there is no narrower scan, and the page says so if a scan is already running. Held rows have nothing to act on until the paired format arrives, and Needs attention rows keep Match to book and Retry import. History records every grab/import/failure and can
blocklist a bad release in one click. A release NZBGet or SABnzbd fails as
broken (missing articles, a failed repair or unpack, a corrupt archive) is
blocklisted for you, with the client's verdict as the reason, so the next
search picks a different one. Blocked releases are listed under
Settings → Blocklist, where you can remove one to let it be grabbed again.
An entry blocks the release only for the book it was filed for when it is
about that book: the book's profile refused the format or the language, the
file turned out to be another book, or you blocklisted a grab or an import of
it from that book's History. Another book that wants the same release, for
example the same work under a second author row or in another account, can
still grab it. A release the download client failed as broken or reported
stalled, a failed or stalled download you blocklist from History, and
anything imported from Readarr's blocklist, is blocked for every book. The
Blocklist tab's "Applies to" column says which: "This book" or "All books".

**Ebook format upgrades.** Off by default. A quality profile can turn on
"Upgrade ebooks that rank below the cutoff" (Settings, Quality Profiles) and
pick a cutoff, one of its ticked ebook formats. Each sweep then searches again,
once, for every imported ebook whose best file ranks below the cutoff, and
grabs a release only if it ranks at or above the cutoff and above the file the
book has. A book that already has a file at the cutoff is left alone. Only
ebook-only books under a profile with a cutoff and a ticked list are searched,
and a book whose file is in a format the profile does not rank (unticked or
absent) is not searched, because Bindery will not guess whether a replacement is
better. Audiobooks and books that track both formats are never upgraded.

What happens to the file you already have is the profile's choice. By default
the old file is kept next to the new one, so nothing is deleted. Tick "Delete
the old file after a verified upgrade" to remove it. The old file is removed
only when the new file's embedded title is identical to the book's title and
its embedded author matches by full name; otherwise it is kept. Identical means
the same words once case, whitespace, hyphens, dashes, apostrophes and common
sentence punctuation are ignored. Any other symbol or number makes the titles
different, so a subtitle, a series suffix such as "Book 2" or "(Series, #2)", a
bracketed note, "C#" against "C++" or a missing "The" all count as different.
A bare surname, "Various" and "Unknown" never match as an author. This refuses many legitimate
removals, which is the price of a setting that deletes files. A file that fails
the match is still imported and simply never vouches for deleting anything. Nothing is deleted for a book
that lives in Calibre, for a file outside your library root folders, or for one
in a folder another book tracks. An upgrade is
held to a stricter content check than an ordinary import: any mismatch refuses
it, even in warn mode, the release is blocklisted for that book, and the file
you have is never touched. With the content check set to off, or for a file with
no readable metadata, the old file is kept whatever the profile says. A
successful upgrade is announced as an Upgrade notification, not as an import.
A second file of the same format is not an upgrade: an upgrade needs a format
that ranks higher, so it never collides with the owned file, and importing a
second file of the same format works as it always did. Profiles that existed
before this feature had upgrades switched off once when Bindery was updated.

## Bringing in an existing library

The most common onboarding stumble. Remember rule 1: **something must create
the catalogue records before any files can attach**. Pick the row that
matches where your metadata lives, then scan:

| You have | Do this first |
|---|---|
| A Calibre library | Settings → Calibre → **Library import** (reads `metadata.db`, creates authors + books) |
| A Readarr install | Settings → Import / Migrate → upload `readarr.db` ([guide](Migrating-From-Readarr-Wiki.md)) |
| An Audiobookshelf server | Settings → Audiobookshelf → configure + **Import** ([guide](ABS-Import-Wiki.md)) |
| A BookOrbit server | Settings → BookOrbit → configure + **Import libraries** ([guide](BookOrbit-Import.md)) |
| A Goodreads account | Settings → Import / Migrate → **Goodreads CSV** (export, filter by shelf, preview, commit) |
| Just a list of authors | Settings → Import / Migrate → **Upload CSV**, one author name per line |
| Only folders of files | Scan the library, then adopt on **Import → In your library**; or use **Import → From a folder** for files outside the library |

Then run **Settings → Storage → Library → Scan Library** to attach your files
to the records. Things worth knowing before you judge the results:

- Library imports create **records only** — no covers, no descriptions, no
  files. Run **Refresh metadata** on authors to fill in covers and details,
  and the scan to attach files. "Fresh import looks empty" is expected, not
  broken. The Calibre library import is the exception on the files half: it
  reads the path of every format Bindery can use from `metadata.db` (not
  Calibre's `ORIGINAL_EPUB` style backups, see
  [Calibre integration](Calibre-Integration-Wiki.md)) and tracks it directly, so
  those books arrive with their files already attached and do not need a scan
  to find them (#1635). In 1.32.1 and earlier it recorded nothing, which left
  a Calibre-managed book looking imported while Bindery tracked no file for it.
- The Calibre library import is also the exception on covers. Each book's
  `cover.jpg` from the library folder is copied into Bindery's data directory
  (`covers/` under `BINDERY_DATA_DIR`) and shown for the book and every one of
  its editions, so a Calibre library has covers straight after import, with
  or without a metadata provider match. A cover a provider has already supplied
  is kept; the Calibre cover only fills the gap, and **Refresh metadata** can
  still replace it. Earlier versions recorded the library path instead, which
  the browser could not load, so Calibre-imported books had no cover at all
  (#2564). On the first start after upgrading, Bindery copies those covers in
  and repairs the existing rows in the background; the library must be
  mounted at the same path for that pass, and any it cannot read are picked
  up by the next start or the next library import.
- The Calibre library import reads `metadata.db` read-only and honours
  Calibre's write-ahead log, so an author you merged or a book you deleted in
  Calibre, Calibre-Web-Automated or `calibredb` is gone from the next import
  even before Calibre has checkpointed it back into `metadata.db` (#2631).
  There are two exceptions. A library directory mounted read-only into the
  container with no `metadata.db-shm` file beside the database (Calibre not
  running), and a library on a network filesystem such as NFS or SMB, where
  SQLite cannot share the write-ahead-log index. In both cases Bindery
  falls back to reading the last checkpoint and logs a warning saying
  Calibre edits will not show until Calibre checkpoints. For the first,
  mount the library writable or keep Calibre running; for a network mount
  there is no workaround on the Bindery side, and Calibre itself does not
  recommend keeping a library on one.
  On macOS, a library on an SMB or AFP share is always read this way,
  without trying the normal open first, because that attempt would end the
  Bindery process (#4515). For a library Calibre keeps in write-ahead-log
  mode this means Bindery sees it as of the last checkpoint; a library in
  the default rollback-journal mode is read as it is on disk. Bindery takes
  no lock for this read, so avoid running an import while Calibre is in the
  middle of writing to that library.
- The scan only matches files whose **author already exists** in Bindery, by
  normalised name — `B. Sanderson/` on disk won't match a "Brandon Sanderson"
  author row.
- The Calibre library import files a book into a series Bindery already has
  under the same title, from the Audiobookshelf import or a metadata refresh,
  when that series holds books by the same author or none yet, instead of
  making a second copy (#2173). See
  [Reading an existing Calibre library](Calibre-Integration-Wiki.md#reading-an-existing-calibre-library)
  for how ties are handled.
- A Calibre book credited to several people is filed under the **first**
  author only. Bindery books carry a single author, so the other credits are
  not recorded. Those co-authors still get their own author page as soon as a
  book credits them first. Older versions filed them as aliases of the primary
  author instead, which silently swallowed their whole catalogue: see
  [Troubleshooting](Troubleshooting-Wiki.md#books-are-filed-under-the-wrong-author-after-a-calibre-import).
- ABS imports that "lose" titles usually didn't: ambiguous matches are parked
  in the **review queue** (Settings → Audiobookshelf) for you to resolve, and
  the import summary counts them.
- Books the scan could not match wait on **Import → In your library**, one row
  per book with a sentence saying why and what to do: add the author, confirm
  a suggested book, or choose one. See [Adopting files already in your
  library](#adopting-files-already-in-your-library).
- **An audiobook row on the book page lists the files inside its folder.** An
  audiobook is registered by its folder, so the row shows the folder path, and
  the file names of every part (with sizes) are listed under it, up to 500.
- **Fix match corrects the link and leaves the file alone by default.** When a
  book page shows the wrong file, the **Fix match** button reassigns it to the
  book you pick. After you pick the book, the modal asks what should happen to
  the file. **Correct the match only**, the default, keeps the file where it
  is under its current name and only changes which book it belongs to, the way
  Readarr's fix match does (#2055). **Also move and rename the file** runs the
  full import instead, so the file is moved into the target book's folder and
  renamed from your naming template, replacing your own layout for that file.
  Choosing it shows the exact destination path before you confirm; the move
  then runs in the background and Bindery cannot undo it for you. Nothing
  happens until you confirm either way. History records the change as **File
  Moved**, naming the book the file came from. With import mode set to move,
  an audiobook folder that also holds a file another book tracks cannot be
  moved this way, since the other file would go with it: the preview shows the
  reason and the move button stays off, while **Correct the match only** still
  works (#3556). A move never replaces a file that is already at the
  destination and that no book tracks: the file arrives under a free name with
  a number added, like a normal import. A file that already sits at its own
  destination is only attached to the book you picked and is not moved. If the
  move is refused or fails, the file goes back onto the book it came from
  instead of being left on no book.
- **An import never takes a file another book already tracks.** If a download
  or a manual import lands on a path that a different book already has, the
  import stops with **Import Blocked** and the Queue row names that book and
  its id. Nothing is recorded or overwritten, and the book you imported for
  stays Wanted. If the file really belongs to the book you imported it for,
  open the book it is attached to and use **Fix match** to move it (#2937).
  When the book holding the path has since been deleted, a download, a manual
  import, adopting the file on the Import page, or adding its author takes it
  over automatically.
- A folder holding both an ebook and an audiobook for the same book attaches
  both in a single scan — one file per format, so a second scan is not needed.
- **Other ebook formats of a book are attached to it.** An EPUB, AZW3,
  AZW, MOBI, FB2, DJVU or LIT file with the same name as an ebook a book
  already has, in the same folder, with a different extension (`Dune.azw3`
  next to `Dune.epub`), is added to that book as another format instead of
  being listed as unmatched. This works for files from earlier scans and for a
  book the same scan matches, so a new folder holding `Dune.epub` and
  `Dune.azw3` attaches both at once. A same name PDF, TXT, RTF, CBZ or CBR is
  not attached this way: beside a real ebook it counts as that ebook's
  companion, as described below, so adopt it from **Import → In your library**
  if you want it on the book. A second copy in the same format has a different
  name (`Dune (2).epub`) and is not attached either, and an audiobook folder
  never counts as an ebook of the same name. Ignoring a file on **Import → In
  your library** does not stop a later scan attaching it this way. The book
  page lists every file, and nothing is deleted (#1357).
- A book with several ebook formats serves one of them through OPDS and
  downloads, in this order of preference: EPUB, KEPUB, AZW3, MOBI, PDF, then
  anything else. The other files stay on the book.
- In a **flat** layout, where audiobooks sit straight in the author folder as
  `Author/Title.mp3`, each file is matched on its own. A tracked audiobook only
  claims the other files in that folder that are tracks of it (the same name
  up to a part, track, chapter or disc number, written as digits or as a word
  like `Part Two`, or a name that starts with its number such as `02.mp3` or
  `02 - Chapter Two.mp3`; a chapter title after the number is ignored), so
  another audiobook by the same author beside it is attached to its own book
  or listed as unmatched (#1985). Titles that differ only by a number, such as
  `Saga 1.mp3` and `Saga 2.mp3`, still read as tracks of one audiobook; give
  each book its own folder to keep them apart.
- A PDF, TXT, RTF, CBZ or CBR sitting in a folder that also holds audio is treated as
  an **audiobook supplement** (the companion PDF Audible-style releases ship)
  and is not attached as the book's ebook. The same file in a folder with no
  audio in it is treated as an ebook as usual.
- When one of those same file types competes with a **real ebook** (EPUB, MOBI,
  AZW3, FB2, DJVU) for the same book, the real ebook always wins and the other
  file is counted as already tracked rather than listed as unmatched — a
  `Book (notes).txt` beside `Book.epub` can no longer take the book's ebook slot
  by sorting first in the folder. Nothing is excluded outright, so a library of
  TXT, RTF or PDF files still attaches normally: those files are only passed
  over when a better file for the same book exists.
- The same two rules apply when **adding a book** and Bindery checks whether you
  already own it: a cue sheet or notes file next to an audiobook is never taken
  as evidence you own the book, and a real ebook wins over a supplement-class
  file when both match (#2240).
- That check never takes **another volume of the same series** as the book you
  are adding. Volume numbers are compared whether they sit in the title or only
  in the book folder, so in a `Defiance of the Fall 01/…_B094JZMCJX_….m4b`
  layout, adding volume 17 no longer attaches volume 1's file and skips the
  search (#2810). A file that already belongs to another book is never
  attached to the new one either; the new book stays wanted and is searched.
- The library scan follows the same volume rule. An untracked `Defiance of
  the Fall 01` folder is never attached to a wanted volume 17, however alike
  the titles look; it goes to volume 1 if that book is in your library, and
  otherwise waits on **Import → In your library**, where volume 17 is not
  offered as its suggestion either (#2860).
- An exact title is attached in preference to a shorter partial one, and two
  near-tied non-exact titles are left for you to choose (#2941).
- A file is never attached to a book that is a different work with a similar
  title. Titles in one series share most of their words, so the similarity
  score alone cannot tell `Harry Potter en de Relieken van de Dood` from
  `Harry Potter en de Orde van de Feniks`. After the best title is chosen, the
  scan sets aside the words both titles share and compares what is left. When
  each title has words the other lacks and none of them is close (`relieken
  dood` against `orde feniks`), the file is left unmatched for **Import → In
  your library**, even when the book it really belongs to is excluded. A
  book that close in title is not offered as the file's suggestion either, so
  Confirm never points at it. Loose, low scoring guesses are still listed for
  you to judge. A title with a subtitle added or dropped, a spelling or accent variant
  (`Æsop` and `Aesop`), a series note in brackets, an abbreviation (`Dr.` and
  `Doctor`, `Mr.`, `Mrs.`, `St.`, `Jr.`, `vs`) and the Philosopher's Stone and
  Sorcerer's Stone pair are still the same work. Other alternate titles of one
  book are not recognised and wait on the Import page. Adding a book runs the
  same check before it decides you already own the book (#3388). This check
  only adds rejections: it never makes a file match that did not before, and it
  does not stop a title that contains the other, such as `Dune` and `Dune
  Messiah`, from matching as it always did. It can also leave a genuine match
  unmatched, for example when the file name carries a word the catalogue title
  does not, such as the author's name, so that file waits on the Import page to
  be confirmed.

## Adopting files already in your library

A library scan attaches every file it can match with confidence and leaves
the rest for you. Those books wait on **Import → In your library**, the page
`/import` opens on. Each row is one **book**, not one file: a 193 track
audiobook folder is one row, a folder whose audio subfolders are all discs
(`CD1`, `Disc 2`, `Disk 3`, or the book's own title in front, as CD rips name
them: `Fjellvinden (2002)/Fjellvinden Disc 1`) is one row named after it, and `Dune.epub` beside
`Dune.mobi` is one row. An `Artwork` folder without audio, or a hidden or
system folder such as `@eaDir`, does not stop a disc set from grouping.
Folders named `1`, `2`, `Book 1` or `Part 1` stay separate rows; when they are
really one book, adopt each of them into it.

A folder is one row only when its audio is the parts of one book. A folder that
holds several single file audiobooks (`Author/Series/One.m4b`, `Two.m4b`), and a
lone file directly in an author folder, give one row per book, and each book is
registered by its file, never by the shared folder. Names that differ only by a
number (`Saga 1.m4b`, `Saga 2.m4b`) or all start with their number
(`01 - Foo.m4b`, `02 - Bar.m4b`) read as parts of one book.

**Adopting registers the files where they are.** Nothing is moved, renamed or
queued, and no indexer search starts. It is the scan's own match with you
supplying the answer, so **Undo** can take it back exactly.

When the path explicitly names a series and number, the editor also offers to
add the book to that series. This is always an opt-in choice: create a new
manual series from the path's name or choose one already in your library.
Bindery does not guess that two series with the same title are the same. Undo
removes only the unchanged membership it made and keeps any later edits.

How to work through the list:

- **Strong match** means the title is very close and the author is the same.
  **Confirm** adopts it in one click.
- **Possible match** means the title is only similar, or the author differs.
  Click the suggested title to check it in the editor, where it is already
  selected, and adopt it from there.
- Suggestions come from **every book by the author the scan matched**,
  whatever its status, and each shows that status. A book you skipped or one
  that is already **In library** is never a one click Confirm; adopting into a
  book that already has a file adds the new file alongside it (#2879).
  Suggestions are worked out by the scan, so a book added since the last scan
  appears after the next one; until then, search for it in the editor.
- **Files that name another author than their folder** say so: the row reads,
  for example, **Files say Katy Evans, folder says James Patterson**. The
  author comes from the audio tags, or from track names that all read
  `Author - Title 1`, `Author - Title 2` and so on. Artist, Album Artist and
  Composer are all checked, so a narrator in Artist beside the author in Album
  Artist is not a conflict, and neither are credits such as Various Artists,
  Unknown Author(s), Anonymous, Full Cast, or an audiobook publisher such as
  Brilliance Audio, Recorded Books or Tantor Audio, however they are
  punctuated. Such files are also never attached by the scan to the
  book their folder is named after. The row is named after the
  book the files name (the album tag, or the title in those track names), and
  suggestions come from the files' author first, scored on that title. Books
  by the folder's author are still listed below them, marked **Folder author
  only**, but they are never preselected and never a one click Confirm. When
  the files' author is not in your library, the row offers **Add author** for
  them, not for the folder's author (#2942).
- **Choose book** opens the row in place: the suggestions with their scores,
  a search of your library (prefilled from the file), and a collapsed
  **Search metadata**. Metadata providers are only asked when you press Search
  there, so opening rows never spends provider quota. **Add and adopt** adds
  the book from metadata and adopts the files in one step.
- **Books whose author is not in your library** and that share a folder are
  one row: that is one decision. **Add author**, then **Scan now**, and the
  scan attaches what it can by itself. Open the row to see its books, which
  you can still choose or ignore one by one. Its **More** menu has **Ignore
  folder** to set all of them aside.
- **More** on any row holds the rest: Choose book, Show files, Ignore.
  **Ignore** hides a row that is not a book you want tracked. Later scans keep
  it hidden. The **Ignored** list brings any of them back.
- **The folder list** on the left filters the table to one author folder. An
  amber dot marks a folder whose author is not in your library.
- Each row says in one line what the scan found. Hovering it shows the full
  explanation and the scanner's reason code, for bug reports; the editor
  shows the explanation too.
- A **Series hint** such as `Discworld #8` appears only when the file path
  explicitly names both a series and its position. It is a prompt to check the
  book's series after adoption, not an automatic series change: collection and
  box-set folders can look similar, so Bindery never creates a series link
  from a path alone.
- Keyboard: arrow keys move between rows, **Enter** opens one, **Esc** closes
  it, **i** ignores, **u** undoes, **/** jumps to the search.

What adopting does to your library:

- Choosing a book **already in your library** attaches the files to it and
  changes nothing else: its owner and its monitored flag stay as they were.
- A book added from metadata is added **unmonitored**, in the format you
  adopted (ebook or audiobook), so Bindery never goes looking for the other
  format behind your back. It and a new author are owned by the admin who
  adopted them. The author's other books are not added.
- **Undo** removes exactly the file entries the adoption made, and only while
  each still belongs to the book it was adopted into; a file that has since
  moved to another book stays with that book. If the files were adopted into a
  book that was Skipped, undoing the adoption restores it as Skipped (including
  when multiple adoptions were made into the same Skipped book). A book or author the adoption
  created is removed too, unless something else now depends on it (another
  file, another book by that author, excluded or not, another adopted row),
  or the book has been used since: monitored, edited, linked to a series, or
  searched for or downloaded. Then the book stays and Undo says so.
- If Bindery stops in the middle of an adoption, the next start reverses what
  that adoption had done and the book is back in **Needs a decision**.
- Only an admin can see or act on this list, because it shows server paths.

Things worth knowing:

- Only regular files inside your library folders are listed. A symlink is not
  adopted, including one inside the library that points elsewhere.
- **Too small to be a book**: an ebook format file under 4 KiB (a notes,
  readme or link file, about two pages of plain text at most) is never
  attached to a book automatically: the library scan does not match it to a
  book, and adding an author does not treat it as a book you already own. It
  is listed here on a row of its own with that label and no suggestion, and
  cannot be adopted. Ignore it, or delete it from the folder. A notes file
  beside the book file that matched is still counted quietly as that book's
  companion and not listed. Audiobook tracks are not judged by size, and
  files already tracked are not affected (#2944). The same floor applies to
  the files an automatic import takes from a download (#3224). If a file that small really
  is the book, **Manual Import** is the override: it imports whatever file
  you pick, whatever its size.
- **In your audiobooks folder** / **In your ebooks folder**: when
  `BINDERY_AUDIOBOOK_DIR` is its own folder, a row found in the other
  format's folder (say an `.epub` under the audiobooks root) says so, and its
  suggestion is never a one click Confirm. You can still adopt it after
  checking. With one combined folder for both there is nothing to label.
- A scan that finds no files at all (an unmounted volume, say) changes
  nothing on this list, so your ignores and adoptions survive it.
- An adopted row stays, with Undo, for as long as its book exists. An ignored
  row is forgotten 30 days after a scan last saw its files, counted only by
  scans that found files in that row's library folder, or once that folder is
  no longer one of your library folders at all.
- One scan lists up to 20,000 books from up to 50,000 unmatched files. A
  larger library says so; adopt or ignore some and scan again.
- **From a folder** (`/import?view=folder`) is the other way in: point it at a
  configured library or download folder, such as your downloads, and it imports
  what it matches into the library, moving or copying the files. Use **Browse
  folders** beside the path field when Bindery runs in a container: it lists
  only those configured sources and their contained folders, using the paths
  Bindery sees inside the container.
- It lists one row per **book**, the same idea as the list above. A folder of
  audio is one row, and so is a folder whose audio subfolders are all pieces of
  one recording (`CD1`, `Disc 2`, `Disk 3`, `Part 4`, `Chapter 5`, or the
  book's own title followed by a CD or disc number, `Fjellvinden Disc 1`). Subfolders
  named `Book 1`, `Vol 2` or a bare `1` are separate books, because a series
  stored that way is several books rather than one long one, so each gets its
  own row and its own match.
- Point it at an audiobook's own folder and every track is a row, because the
  folder you scan can just as well be a downloads folder of separate one file
  audiobooks. Pick the book on one track and press **Use this book for the
  other tracks in this folder** to give every track in that folder the same
  book. Tracks imported together for one book land in one audiobook folder,
  named from your audiobook file template, the same as a downloaded multi part
  audiobook. Importing an audiobook onto a book that already has one is
  refused rather than split into a second folder: the files stay where they
  were and the queue says why. Delete the existing audiobook first to replace
  it.
- An ebook in another format than the one a book already has, an AZW3 for a
  book with an EPUB, is listed and imported next to the existing file, so the
  book keeps both. Only a file in a format the book already has is hidden as
  already imported (#1357).

## Restyling files you already have

Your naming template only applies to files Bindery places itself, so changing
it leaves everything already on disk where it was. **Rename files** is the
catch-up: it recomputes where every file Bindery tracks should live under the
current template and moves it there. It reaches the same renamer the import
path uses, so a reorganized library and a freshly imported one come out
identical. For the template syntax itself, see
[File naming templates](File-Naming-Wiki.md).

Nothing moves until you say so. The preview lists every tracked file with its
current path, the path the template computes, and why it will or will not move:
**Will move**, **Already correct**, **Destination exists** (something else is
already there, or the path is inside a folder another book tracks, so it is
skipped rather than overwritten or mixed in with that book), **Not on disk**, or
**Error**. Pressing the button applies only the clean moves, and it recomputes
each destination on the server rather than trusting the list you were shown, so
a file that changed under you is skipped instead of moved somewhere stale. A
move is always a move, never a copy, so hardlinks survive and nothing is
duplicated. Bindery also prunes the folder a file left behind when it empties,
and refreshes the `metadata.opf` sidecar when you have that turned on (see
above for what it will and will not overwrite). The dialog also lists files that
are already correct but still need a sidecar, and the result counts how many
sidecars were written and how many were skipped.

An audiobook folder moves as a whole, so one that also holds a file another
book tracks (say a second copy of the same title added from another metadata
provider, whose ebook ended up in that folder) is shown as **Error** and left
where it is, with the file named in the reason (unless it belongs to another
user's book). Moving it would take the other book's file along and leave that
book pointing at a path that no longer exists. Move that file out of the
folder, or use Forget this file on the book it belongs to, and run Rename files
again.

When a book's ebook sits inside its own audiobook folder, Rename files moves
the folder first and repoints the ebook's row at its new place inside it, so the
ebook does not show as missing and the book is not split into two folders. An
author folder that is a symlink is never removed when a move leaves a folder
under it empty.

The file extension comes from the file's current name. If a file has lost its
extension (for example from a template with `{Title}{ext}` and no dot), Bindery
takes it back from the file's rename history, or failing that from what is
inside the file (epub, mobi, pdf and similar). History is preferred, except
that a file whose contents are clearly a different format (a PDF, say) gets the
extension of its contents. Content sniffing cannot tell mobi, azw3 and prc
apart, so a file recovered that way gets `.mobi`, which Calibre and Kindle tools
read by content. Fix the template to
`{Title}.{ext}` and run Rename files again to repair those files. A file whose
extension cannot be worked out is shown as **Error** and left alone, and so is
any move where the template would produce a name with no extension. Put a dot
before `{ext}` in the ebook template, and leave `{ext}` out of the audiobook
folder template, which names a folder and has no extension to fill in. Saving
an audiobook template with `{ext}` is refused.

Three scopes, all the same preview:

| Scope | Where |
|---|---|
| One book | the book page, **More** → Rename files |
| One author | the author page, **More** → Rename files |
| Your whole library | Settings → Storage → Library → **Reorganize Library** (#2296) |

**External import mode.** If ebooks or audiobooks are in External import mode, another
tool owns that layout, so the dialog shows a warning and the Rename button stays off
until you tick a confirmation. Only files of those formats are affected.

**Run Scan library first.** Reorganize only knows about files already attached
to a book, so anything sitting in your library that no scan has matched is
invisible to it and stays where it is. That is why the library scoped button
lives directly below the scan button rather than beside it. It is admin only,
like everything else on that tab that names server paths.

## Metadata: where book data comes from

- **OpenLibrary** is the default primary provider — it decides what an
  author's catalogue looks like. It is community data: expect occasional
  duplicates, language mix-ups, and box-set entries. The "primary" selector
  (Settings → Metadata Profiles → Library Defaults) offers OpenLibrary,
  **DNB** (German National Library), **Nasjonalbiblioteket** (National Library
  of Norway: Norwegian books under their original titles, only used when chosen
  as primary), **BnF** (Bibliothèque nationale de France: French editions under
  their French titles, translations included, only used when chosen as primary),
  **BNE** (Biblioteca Nacional de España: Spanish editions under their Spanish
  titles, only used when chosen as primary),
  and **Hardcover**. Switching the primary away from Nasjonalbiblioteket, BnF or
  BNE switches it off entirely, so authors linked to it stop syncing until you
  relink each one with "Link metadata" on their page.
  A search from Add Book gives the primary provider 20 seconds to answer and
  every other provider 8, so a slow primary can make a search take up to 20
  seconds; a provider that misses its deadline is left out of the results.
- **BnF** suits a library of French editions whose indexers name releases
  after the French title ("Alice au pays des merveilles", not "Alice's
  Adventures in Wonderland"). Its data is under the Licence Ouverte / Open
  Licence 2.0, credited in Settings where you choose it, and each BnF book and
  author page shows the credit with the date its record was retrieved;
  Bindery fetches no covers from BnF, so covers come from the other
  providers. BnF is moving its catalogue to a new record model until the end
  of 2026, and records created since June 2026 are not yet linked to their
  author, so Bindery finds those by the author's name, only when no other
  person in BnF's authority file has the same name, and treats an author's
  BnF catalogue as possibly
  incomplete: catalogue reconciliation never offers to remove a book because
  BnF did not list it. BnF publishes no rate limit, so Bindery sends it at most
  one request a second; refreshing an author with a long catalogue can take
  around fifteen seconds.
  Two people who share a name in the BnF or BNE authority file both appear in
  Add Author, each with their life dates or occupation beside the name.
- **BNE** suits a library of Spanish editions. Its catalogue records are CC0
  1.0 and are credited as "Origen de los datos: Biblioteca Nacional de España",
  with the retrieval date, on each BNE book and author page. Bindery fetches no
  covers from BNE, so covers come from the other providers. BNE's records name
  authors by heading only, with no author identifier, so an author is the name
  heading alone and their catalogue is a search for that name. Two people
  catalogued under the same heading are one author, and one person under two
  spellings of the heading is two. The dates in a heading appear in search
  results but are not part of the author, so they are lost when the author is
  added. A heading longer than 84 bytes cannot be turned into an author ID, so
  such an author is left out of author search and its books come without an
  author. The search reads the newest 1000 records at
  most and is never treated as complete, so catalogue reconciliation does
  not offer to remove a book because BNE did not list it. BNE has no author
  photos or biographies and few book summaries, and Bindery does not read its
  publisher series. BNE publishes no rate limit, so Bindery sends it at most one
  request a second; refreshing an author with a long catalogue can take a
  minute or more.
- **Hardcover** is an enricher by default — it improves search results,
  ratings, and series data, and powers import lists and the Discover wishlist
  row. **Without an API token (Settings → API Keys) Hardcover is silently
  skipped everywhere.** The free token is the single highest-value config for
  metadata quality.

  It can also be promoted to *primary*, which is worth doing if OpenLibrary
  refreshes bury your wanted list in translations and box sets. Hardcover's
  catalogue is editorially curated: refreshing a prolific author typically
  yields only the English-language works, without the translated editions,
  omnibus bundles, alternate-title duplicates, and non-book merchandise rows
  OpenLibrary returns as separate works. The trade-off is a thinner long tail
  — obscure, self-published, and very old titles are more likely to be missing
  — and the API token becomes load-bearing rather than optional, so the
  selector stays disabled until you save one.

  When a metadata profile restricts languages, Bindery checks Hardcover's
  editions for each author work in one batched request. This happens whether
  Hardcover is the primary provider or supplements OpenLibrary, so the
  Hardcover works merged into an OpenLibrary author are checked too. A
  translated default edition is not treated as the language of the whole work:
  any edition in an allowed language keeps the work, while a work is rejected
  as non-allowed only when the lookup completes and finds no allowed edition
  and some edition, default or not, records another language. A work with no
  language on any edition stays unknown. This filtering evidence does not
  rewrite the displayed language, which remains the
  provider's preferred/default language or the user's locked value. If the
  evidence is indeterminate or its lookup fails, normal refreshes fall through
  to the existing edition-sampled, author-majority, and scalar language before
  applying **When book language is unknown**. The author-majority fallback is
  not applied to a work whose title is written in a different script from the
  author's other titles (a Cyrillic title in an English author's catalogue, for
  example), so such a work stays unknown. OpenLibrary edition sampling only
  runs for OpenLibrary works, and takes the language and a missing cover from
  the edition OpenLibrary features on the work's own page first, falling back
  to a small sample of its editions (and a cover in the sampled language) only
  for what that edition lacks. **Reconcile catalogue** treats a
  failed lookup as indeterminate rather than offering the row for removal.
- **Covers from your own files.** When no metadata provider has a cover for
  a book, Bindery uses the art embedded in the file you import (M4B, MP3,
  FLAC, EPUB, and the cover a MOBI, AZW or AZW3 file marks as its cover), or
  a `cover.jpg` / `folder.jpg` in a multi-file audiobook's folder. Books already in your library pick theirs up on the next library
  scan. A provider's cover is never replaced, so this only fills blanks.
- **Your own cover.** **Upload cover** (or **Change cover**) under a book's
  cover sets it from a JPEG, PNG, WebP or GIF image of up to 10 MB. It
  replaces whatever cover the book had, and a refresh keeps it, since
  refresh only fills an empty cover.
- **Google Books** (free API key) and **Audnexus/Audible** (audiobook
  narrator, duration, by ASIN) enrich further.

For a Hardcover audiobook, the chosen audio edition can fill a missing book
duration before indexer search. Audnex may update that duration when an ASIN is
available. Explicit audio formats take priority over an unknown format with a
runtime; runtime breaks ties between equally ranked editions. A runtime alone
does not turn a known print format into an audiobook. Edition hydration respects
a manually locked language, including a language deliberately cleared to empty.
If a pending metadata update conflicts with a book edit made during fetching,
the newer edit wins; a later refresh can fill remaining gaps. This includes
language detected from an imported EPUB. Hydration uses the current monitoring
and ASIN values before searching and retains provider series links during ingestion.
This refresh also runs when the edition fetch is empty, unchanged, or fails.
If a book is rebound while editions are being fetched, later edition writes for
the old book identity are skipped.

Audnex enrichment follows the same rule. When an Audiobookshelf import or a
Hardcover list sync enriches a book you edited while the Audnex lookup was in
flight, your edit is kept and that enrichment is skipped. The **Enrich from
audnex** button on the book page retries once on top of your edit; if the book
keeps changing it asks you to try again. **Rebind** does the same when the book changes while
the new record is being fetched.

The same goes for the other writes that follow a provider lookup. When an
Audiobookshelf import merges a book or an author with its upstream record and
you edit it during the lookup, the merge is applied on top of your edit; if
the row keeps changing, the merge waits for the next import. That protects the
fields the merge does not take from upstream, such as monitoring, the narrator,
the format and the quality, metadata and root folder profiles. The fields it
does take from upstream follow the usual metadata conflict rules even when you
just changed them: for a book the description, cover, original title, release
date, language and ratings, and for an author the name, description, image,
disambiguation and sort name. A **Refresh Metadata** on
an author re-reads each book it matched by title just before updating it, so
edits made while the refresh runs are kept. The scheduled author metadata
refresh skips an author you edited while its profile was being fetched and
picks it up on the next run.

Which of those a given book actually came from is on the book page, under
**Metadata source**. It names the provider, shows the identifier the book is
bound to with a copy button, and lists any other provider ids the same book is
known by. That is the thing to check before deciding a book needs re-binding,
and the id is what to quote in a bug report. Hover or activate **Links** while
confirming a book in the Add to library dialog or in the book header to open
trustworthy upstream pages for OpenLibrary, Google Books, Hardcover, DNB,
Nasjonalbiblioteket, BnF and BNE records.
Calibre and Audiobookshelf ids remain visible only under **Metadata source**
because they do not map to stable public pages.

When metadata is wrong, you have three levels of fix:

1. **Edit metadata** on the book — edited fields are **locked** so refreshes
   never overwrite them ([guide](Metadata-Editing-Wiki.md)).
2. **Re-bind** the book, or **relink** the author ("Find better metadata", or
   "Link metadata" for an author with no provider link yet), to a different
   provider record when the match itself is wrong. To move many authors to
   another provider, select them on the Authors page and choose **Change
   metadata provider**. Only authors with no provider link yet and exactly one
   match by name are linked straight away, and only on OpenLibrary or
   Hardcover; the rest are listed for you to check. A later refresh reads the
   new provider, so a differently titled book can be added twice and, with
   automatic grabbing on, downloaded again.
3. A **metadata profile** (languages, minimum page count, minimum edition
   count, skip part books, skip fractional series positions) filters what a
   catalogue sync lets in, and what
   **Fill gaps** or **add all** on a series creates
   ([#2208](https://github.com/vavallee/bindery/issues/2208)). Adding a single
   row from a series is an explicit pick and is not filtered. Filters screen
   books as they arrive; **Reconcile catalogue** on an author applies them to
   books already stored.

Box sets need no setting. A work whose title plainly names a bundle ("... Box
Set", "3 Books Set", a title ending in "(Set)" such as "Just Beyond (Set)",
"Carton of 10 Signed Copies") is dropped from every author catalogue as it is
fetched, on any provider. **Skip part books** in the metadata profile adds the
shapes that are a judgement call, and is off by default because each of them has
real single books it would wrongly catch: a title ending in "Omnibus",
slash-separated titles like "Title A / Title B", "Books 1-3", a parenthesised
series range such as "Harry Potter (series) 1-3", and a count of books with no
"set" word, either at the end of the title ("... - 10 Books") or as a retailer
listing ("2 Daniel Silva Books!"). A real single title that ends in a count,
such as "Top 100 Books", is caught too. A title that merely starts with a
number, like "10 Books That Changed America", is not touched. Neither filter
touches "Trilogy". A bundle already in your library is left alone; it just stops
being offered back by the catalogue.

Novellas need a setting. Many series number their novellas and short stories
with a fraction: a prequel novella at 0.5, or a story between books 7 and 8 at
7.5. **Skip books at a fractional series position** in the metadata profile
keeps these books out
([#4453](https://github.com/vavallee/bindery/issues/4453)). It is off by
default. When it is on, Bindery skips a book only if every series number the
book has is a fraction. A book with a whole number in any series is kept, for
example a novella that is 7.5 in the main series and 1 in a separate novellas
series. A blank series number is ignored, so a book with a fraction in one series and a blank number in another is skipped, and a book with no series number at all is kept. Some full-length prequels are
numbered 0.5, so check the series before you turn the setting on. The filter can
only use the series numbers that the metadata source supplies. Hardcover
supplies them more often than OpenLibrary, so on OpenLibrary fewer novellas are
skipped. The filter never skips or removes a book that has a file, and it does
not apply to a single book that you add by hand. For books that are already
stored and have no file, an author refresh keeps them. **Fill gaps** does not
put an unmonitored one back on Wanted, and **Reconcile catalogue** offers a
wanted one for removal.

A **metadata refresh** re-syncs an author's metadata from the provider:
covers, descriptions, ratings, genres and series links on the books you
already have. It only *adds* newly-discovered works for an author you monitor
and have set to take new items — an unmonitored author, or one set to *Don't
add them*, is refreshed in place and never grows. (Exception: an author with
no books at all is populated, which is how bulk **Refresh metadata** repairs
an import that landed an author but no catalogue.) When a refresh declines to
add works, the author page says how many and why.

**Refresh metadata** on a single author asks the metadata providers for
current data: the bio, the photo, the book list and, when the default media
type is audiobook or both, the Audible catalogue. The page waits for the
refresh to finish and then shows the result, so a bio, photo or new book added
upstream shows up on the first click. The Refresh button is freed after a
minute; a refresh that takes longer carries on in the background, and the page
keeps watching it and shows the result when it ends. The same goes for the
sync that adding an author starts: until it ends, the author page says the
catalogue is being fetched rather than that the author has no books, which for
a large catalogue can take a few minutes. Clicking Refresh again while a refresh for that author is still
running waits for that one instead of starting another. If the refresh
already running was a scheduled, bulk or Refresh all one, which read the
cached copy, the page waits for it to finish and then runs its own refresh.

A refresh also corrects the release date of books you already have. When the provider's record for a book carries a different release date than yours, the book takes the provider's, and a book with no description takes the provider's. The release year feeds the `{Year}` naming token and the year used when searching, so a corrected date can change the folder or file name the next time that book is imported or reorganised. It never empties a field and never touches a field you edited (those are locked). It never replaces a description you already have, and a provider date that only gives the year does not replace a more precise date in the same year. It also leaves alone a field you settled on the Audiobookshelf conflicts page, a date the primary provider did not supply itself (one filled in from a secondary provider), and books you excluded. The book must come from the same provider that answers: a book from another provider, for example an OpenLibrary book while Hardcover is the primary, is skipped, and so is a book that was matched by title or by another work's id rather than by its own id. A refresh also fills a language for a book that has no file yet (a book with a file takes its language from the file) and never replaces a language that is already there. It fills genres the book lacks, and when Hardcover matches the book its genres replace the current ones unless you edited them. Titles are not updated by a refresh. To make a refresh stop changing a date, edit it so it locks.

The book page shows a release date stored as exactly January 1 at UTC midnight as the year alone ("Published 1962"). Several providers store a year only date that way and the stored date does not record that, so a book that really came out on January 1, or one whose date you set to January 1 in the Edit dialog, also shows only its year on the book page. Dates with any other day or time show in full. The stored date is unchanged, and the Edit dialog still shows it in full (#4662).

When a provider fails outright, Bindery keeps the copy it fetched in the last
24 hours rather than replacing it. How well a refresh can spot a catalogue
that came back short depends on the provider:

- **OpenLibrary** reports when a request failed along the way. Bindery then
  keeps the earlier copy and adds any new books the partial answer did
  include.
- **Other providers** (DNB, for example) cannot say their answer is short. An
  empty book list is treated as a failure while Bindery holds an earlier
  copy, so it never wipes the catalogue, but a list that is merely shorter
  than before is taken as the current catalogue.
- If the **Hardcover** supplement fails, the refresh uses the earlier copy of
  the catalogue as it is, because Hardcover is what identifies the box sets
  and omnibus editions to leave out.

**Refresh all metadata**, the bulk Refresh action and the scheduled refresh
reuse what Bindery fetched in the last 24 hours instead, which keeps a whole
library refresh from hammering the providers; a change upstream reaches them
within a day.

### New releases arrive on their own

Following an author means their next book shows up without a click. Bindery
can check each monitored author's catalogue on a schedule and add the books it
does not have yet. It **ships off**: nothing is checked until you pick an
interval, and **Weekly** is the one to pick if you are not sure. This is the
same sync as **Refresh metadata**, so the same rules apply: the author must be monitored and set to
take new items, the metadata profile's language and junk filters still run,
and each new book is monitored or not according to the author's monitor mode.

- **Turning it on and how often:** Settings → Schedules → **New release
  discovery**. It starts on Off; choose Daily, Weekly or Monthly to turn it
  on, and Off again to stop it. The change applies within the hour, no
  restart.
- **How it spreads out:** every hour Bindery checks a small share of your
  authors (at most 25), so a week's worth of checks is spread over the week
  instead of arriving in one burst. Authors never checked go first. One
  author gets at most 10 minutes; one that takes longer is counted as checked
  and waits for its next turn.
- **Your refreshes come first:** while **Refresh all** or a bulk refresh of
  selected authors is running, discovery stops until the next hour. A
  **Refresh metadata** click on an author discovery is checking right then
  says so; try again a minute later. A bulk refresh that reaches that author
  waits while the check writes its new books, so nothing is added or
  announced twice. That wait lasts at most as long as one author's check, 10
  minutes at worst. Adding a single book never waits for it.
- **Changes since the hour started:** an author you unmonitor, delete or set
  to *Don't add them* while a pass is running is skipped.
- **Grabbing:** discovery only adds books. A new monitored book is picked up
  by the next wanted search, and only when **auto grab** is on.
- **Opting an author out:** set their **Monitor new items** to *Don't add
  them*. Unmonitored authors and Calibre library authors are not checked
  either.
- **When a provider struggles:** every metadata provider waits and retries
  when it is told to slow down, honouring the provider's own `Retry-After`,
  and holds its other requests for that long too. When a provider still
  refuses with a rate limit after that, the pass stops and the remaining
  authors wait for the next hour. When three authors in a row fail because the provider is down (server
  errors, network failures, timeouts), the pass stops too, and those three
  are tried again in about six hours rather than a week later. An error about
  one author, such as an author the provider no longer knows, counts that
  author as checked, so broken authors cannot hold up everyone else.
- **Covers:** discovery looks up covers only for the books it adds. A book you
  already have that has no cover gets one from **Refresh metadata**, not from
  discovery, which saves a provider call for every such book.
- **Getting told:** a webhook with **New book** turned on receives one
  `bookAnnounced` message per author run that added books to an author you
  already had, listing up to ten titles. It is **off for every webhook until
  you turn it on**, existing ones included. The first fill of a newly added
  author, refilling an author whose books you had all deleted, and adding a
  single book never send it.

**A risk worth knowing.** OpenLibrary can be edited by anyone. A false "new
book" added to an author you follow becomes a Wanted, monitored book, and with
auto grab on the next wanted search will try to download it. This could
already happen when you clicked Refresh; discovery makes it happen without
you. The profile filters, the small hourly batch and the `bookAnnounced`
message are the mitigations, and *Don't add them* on an author, or leaving
discovery Off, removes it entirely.

Discovery follows authors only. A **series** has its own check: turn on **Add
to shortlist** on the series and pick an interval under Settings → Schedules →
**Series checking**. It ships off, and picking an interval makes every series
already shortlisted start adding books. See
[Monitoring a series](Hardcover-Series-Wiki.md#monitoring-a-series).

Changing a provider or tightening a metadata profile does not silently delete
old catalogue rows during refresh. To apply the new catalogue rules to an
author's existing rows, open the author, choose **More → Reconcile catalogue…**,
and review the preview. Every candidate starts selected; clear any row you do
not want to remove before applying. Apply removes only selected metadata-only
rows whose status is still Wanted. Books in the library, excluded books, books in
another active status, and any row with `filePath`, `ebookFilePath`,
`audiobookFilePath`, or a tracked `book_files` entry are protected. No files
are deleted. Apply fetches the provider again and rechecks the database
safeguards, so a row that gained a file or changed status after preview is
skipped. If the provider returns a partial catalogue, missing works are kept
rather than guessed stale. OpenLibrary's `searchAuthorWorks` lookup currently
requests at most 200 works (`limit=200`), so authors with more than 200 works
remain marked partial: the warning may stay visible, and reconciliation will
not remove their `not_in_current_catalogue` rows. With a complete catalogue,
an absent row from that same provider may be actionable. A row from a different
provider is kept as indeterminate when Bindery cannot correlate it to the
current catalogue; changing providers alone is not evidence that a work is
obsolete. A correlated work that the metadata profile explicitly rejects can
still be removed for that rejection reason. The preview lists each
indeterminate row separately with its provider and the incomplete-evidence
reason so it can be reviewed manually; these informational rows have no
selection control and cannot be sent for removal.

### Reviewing duplicate titles

**Duplicate titles.** The same book often reaches the catalogue twice under
slightly different titles — "The Martian" and "Martian", "Dune" and "Dune
(Unabridged)". Open the author and choose **More → Review duplicates…** to see
groups of titles that look like the same book. Each group shows which rule
matched (identical after normalisation, a leading article dropped or filed behind
a comma as in "Trace of Death, A", an edition
marker dropped, or one title being the main title or subtitle of the other),
and each row shows the rules that pulled it in. A main title or subtitle match
only counts at a colon, bracket or spaced dash, so Asimov's "Foundation" is not
flagged against "Foundation and Empire", and it is skipped when the two books
are known, different entries in the same series ("Mistborn" against "Mistborn:
The Well of Ascension"). Nothing is changed automatically: the only action is
**Exclude** on a row you judge to be the duplicate, which marks it excluded
without deleting anything. An excluded row stays in its group, struck through,
with an **Include** button to undo it; a group leaves the report once fewer
than two of its rows are still included.

**The evidence on each row.** Under every title the review shows what Bindery
already knows about that row, so you can decide without opening each book:
whether it has files (ebook, audiobook, and the format, such as epub or m4b),
its status (Wanted, In library, Skipped), release year, language, ISBN, ASIN,
and series with position. The rows are numbered, and above them the group
lists what the rows agree or disagree on:

| Marker | What it means |
|--------|---------------|
| Rows share an ISBN or ASIN | strong evidence they are one book |
| Rows hold the same series position | strong evidence they are one book |
| Rows hold different positions in one series | probably different books of that series |
| Release years more than a year apart | possibly a different book, or an old and a new edition |
| Different languages | possibly a translation rather than a duplicate |

Languages are compared by meaning, so "en", "eng" and "English" agree, and
series positions by number, so "1" and "1.0" agree. An unknown year, language
(including "und" and "mul") or position never counts as a disagreement.

**Which row to keep.** When exactly one row in a group has files, it is marked
**Keep: has files**. If the rows also have no disagreement, and something
positively ties each empty row to that one (a shared ISBN or ASIN, the same
series position, or a title that is the same apart from punctuation, a leading
article or an edition marker), the group offers **Exclude the N empty row(s)
in this group**, which shows you the rows it will exclude and asks you to confirm
before it does anything. A title that only contains the other one, such as
"Mistborn" and "Mistborn: The Hero of Ages", is not enough on its own. It is
never offered when the rows disagree, or when more than one row has files,
because then the files alone do not tell you which row is the real book. A row
with files is never part of that suggestion, and if one of the empty rows is
imported after you opened the page, Bindery skips it and tells you. You can
still exclude a row with files with its own **Exclude** button, and Bindery
asks first. Excluding never deletes a file.

**Across the whole library.** On the **Books** page, **Review duplicates**
opens a page listing the duplicate groups for every author, a page at a time,
with the same evidence and the same buttons. It finds exactly the groups each
author's own window would: titles are only compared with other titles by the
same author. After you exclude rows, a group that no longer has two included
rows drops off the list. On a shared install with per user libraries, each
person sees only the authors they could open themselves.

A title filed with its article last ("Trace of Death, A") counts as the same
title as "A Trace of Death", both here and when a refresh decides whether a
book is already in your library, so a refresh no longer adds a second row for
it. Pairs that already exist are never merged for you. They stay as two rows
and appear here as a group, and you choose which to exclude.

### Merging two books by hand

When a provider lists one work as two or three separate books (three
"Mortal Engines" entries that each hold one edition, or a translated title that
never joined the original), an admin can merge them. Open the book that should
go away, choose **More → Merge into another book…** and pick the book to keep
from the list of that author's other books (it shows each one's year, format,
whether it has files and whether it is monitored). Bindery then runs a check
that changes nothing: it lists what would move and, for anything it refuses,
says why and what to do about it. The **Merge books** button stays disabled
until you tick that you understand the merge cannot be undone, and, when the two
books are in different languages, until you also confirm that. The menu item
is not shown to other users or to requesters. The same merge is available as
`POST /api/v1/book/{id}/merge` with `{"winnerId": N}`, described in the
[API reference](API.md); add `"dryRun": true` first to see what would move and
whether anything refuses it.

The book you name as the winner stays, with its title, description, language
and monitored state. The other book's editions, files, history, series
membership and the rest move onto it, and the other book is deleted. Its
provider ids are remembered, so a refresh, Add Book or a series fill does not
bring it back; Add Book answers with the book it was merged into.

Bindery refuses when the books have different authors or belong to different
users, when both already have files (delete the files of one first), when
either is excluded, and when both have a language and the languages differ
(send `"confirmLanguage": true` to merge anyway). Nothing here compares titles
or proposes a merge: you pick both books.

**A merge cannot be undone.** Bindery keeps a record of the merged book's
title and ids, and the book's history says who merged it, but the book itself
is gone.

**What happens to the merged book's ids.** They are dropped: nothing looks the
book up by them any more, and they are remembered only so the book is not
created again. A file that carries the merged book's ISBN still finds the
editions, which moved to the book you kept, but the library scan, manual
import, drop folder, Calibre and OPDS do not match files by ISBN alone.
Audiobookshelf does look books up by ISBN or ASIN: when that lookup lands on
the merged book's id, the import skips linking that item and says so, so the
merged book does not come back. A book whose only file is an audiobook, merged
into a book you want as an ebook, stays wanted, as any audiobook only book
does. If a file path stored only on one of the books is already tracked by a
third book, the merge is refused until that is fixed. If you use Calibre and the book you kept already has
a Calibre entry of its own, the other Calibre entry is skipped on every import
and counted as "merged away" in the import summary.

## How author names are filed

One value decides the order of the Authors list, the order of the OPDS author
feed, and what the `{SortAuthor}` naming token writes: the author's **sort
name**, which is the display name rewritten as "Last, First". Bindery derives
it when the author is created, and a metadata refresh replaces it with the
provider's own sort name whenever the provider supplies one.

So the Authors page is sorted by last name out of the box. **Last name A to Z**
in the Sort menu gives you Asimov, Atwood, Bardugo; the two **First name**
entries are the ones that file Isaac under I (#2805). The merge authors dialog
lists authors in the same last name order, and the Books grid's sort menu offers
**Author A to Z** and **Z to A**, which only the table's column header reached
before.

The Books column of the Authors table reads *have / total*, for example 5 / 12,
and each card in the grid says how many of the author's books are in your library,
by the In library rule under rule 2 near the top of this page (#3092). An author with no books shows a dash.
On an author's own page the book list has a **Sort** control (title, published,
added, each both ways) and Monitored and Language filters beside Type, Status and
Published (#3087); books with no release date sort last.

| Display name | Files under | Rule |
|---|---|---|
| Isaac Asimov | Asimov, Isaac | the last word is the surname |
| Robert A. Heinlein | Heinlein, Robert A. | middle names and initials stay with the forename |
| Martin Luther King Jr. | King, Martin Luther Jr. | a generational suffix (Jr., Sr., II, III, IV) follows the forename |
| Vincent van Gogh | Gogh, Vincent van | a lowercase particle travels with the forename |
| Johann Wolfgang von Goethe | Goethe, Johann Wolfgang von | the same rule, German `von` |
| Ludwig van Beethoven | Beethoven, Ludwig van | the same rule, Dutch `van` |
| Thomas De Quincey | De Quincey, Thomas | a capitalised particle belongs to the surname |
| Dick Van Dyke | Van Dyke, Dick | the same rule, so `van` and `Van` file differently |
| Ursula K. Le Guin | Le Guin, Ursula K. | French `Le` leads whatever its case |
| Daphne du Maurier | Du Maurier, Daphne | French `Du` leads too |
| Jose de la Cruz | Cruz, Jose de la | a compound particle moves as one unit, never under L |
| Seanan McGuire | McGuire, Seanan | `Mac`, `Mc`, `O'`, `Fitz`, `St` and `Saint` are part of the surname |
| Flannery O'Connor | O'Connor, Flannery | the same rule |
| Madonna | Madonna | a single word name is left alone |
| Asimov, Isaac | Asimov, Isaac | a name that already carries a comma is left alone, because someone has already inverted it |
| 村上春樹 | 村上春樹 | a name written entirely in CJK script is already surname first |

Where the particle tables cannot decide, **case decides**: a lowercase particle
in the middle of a name travels with the forename, a capitalised one stays with
the surname. That is the BibTeX "von part" convention, and it reproduces the
Library of Congress outcome without Bindery having to know which language a
name belongs to.

It is a heuristic, and the limits are worth knowing:

- Anyone who writes their own particle against their language's convention is
  filed the other way round.
- A Chinese, Japanese or Korean name written in Latin letters is read forename
  first, because the script is the only signal available. "Cixin Liu" files
  under Liu, and the same name written "Liu Cixin" files under Cixin.
- **There is no field for it.** The sort name cannot be edited by hand, in the
  UI or through the API. An author filed under the wrong letter stays there
  until the metadata provider offers a sort name of its own, which the next
  refresh adopts.

If your naming template uses `{SortAuthor}`, the same value names the folder on
disk, so the letter an author files under and the folder it lives in always
agree.

## Rejecting releases by words in the title

If you never want a kind of release, such as Graphic Audio or full cast
recordings, list the words in **Settings, Schedules, Downloads, Reject releases by
title words** (admins only). Put one word or phrase per entry, separated by
commas or new lines: `Graphic Audio, Full Cast, abridged`. The key is
`search.rejectWords` and it is empty by default, which rejects nothing.

- A release whose title contains any entry is left out of search. Case, accents
  on Latin letters and separators are ignored, so `Graphic Audio` also catches `graphic.audio`,
  `Graphic_Audio` and `GRAPHIC-AUDIO`.
- Only whole words match, and a phrase must appear in order. `cast` rejects
  `Cast` but not `Broadcast`, and `abridged` does not reject `Unabridged`.
- Entries are plain text, never patterns. `.*` is just the characters dot and
  star. Only commas and new lines separate entries: `abridged;dramatized` is one
  phrase, not two words.
- Accents on Latin letters are ignored on both sides, so `Dramatisé` and
  `dramatise` match each other. That is all it promises: German umlauts follow the
  usual spelling rules (`Müller` reads as `mueller`, so the entry `Mueller`
  matches it and `Muller` does not), and letters such as `ø`, `ł` and `œ` stay as
  they are, so `Søren` does not match `Soren`. Numbers and symbols behave as separate words: `C++` becomes `c`, and `2`
  does not hit `12`. A Chinese, Japanese or Korean entry matches a whole run of
  characters, not a piece of one.
- An entry made only of the wanted book's own title or author words is not
  applied to that book, so `Cast` does not drop *Cast Away*, but `Full Cast`
  still does.
- It applies to every search, the automatic ones and the book page's interactive
  search, for every user on the install.
- A rejected release is not gone. It shows in the **Filtered** section of the
  book page with the reason `release title contains the rejected word "..."`,
  and you can still grab it by hand. The same reason appears in the search debug
  view.

## When a webhook fails

Notifications are sent in the background, so a slow or unreachable target never
delays an import. A failed send is retried after 1 minute, 5 minutes, 15
minutes, 1 hour and 6 hours, then given up on. Anything still unsent after 24
hours is given up on too, and a target keeps at most 500 waiting events, so a
very large burst can drop the oldest ones even when the target works. Fixing
the target's URL or headers also fixes what is still waiting; turning the
target off drops it. The
**Test** button sends at once and shows the result. Admins can read what was
sent and what failed from `GET /api/v1/notification/deliveries` (see
[API.md](API.md#delivery-and-retries)); rows are kept for 30 days.

---

## The Dashboard

**Dashboard**, the first entry in the navigation, shows the collection at a
glance. It is about completeness, what you have and what is still missing,
not reading (Bindery has no reader). From top to bottom:

- **Health** (admins only): anything that needs your attention, worst first.
  Each entry says Error or Warning, what is wrong, how to fix it, and has an
  **Open** link to the right place: an indexer that keeps failing or refused
  its API key (a passing **Test** of the saved indexer in Settings → Indexers
  clears a failing entry, as long as the test search answers too; testing
  edited values you have not saved clears nothing, and a rate limit hold still
  runs its course), a download client in error, failed downloads in the queue, a
  root folder that is missing or nearly full, a failed scheduled backup, or a
  background job that has stopped finishing. When everything is fine it is a
  single line, "All N checks passing". It is checked when the page opens;
  reload to check again. Other users do not see it.
- **Four figures**: books in the library, wanted books, complete series and
  authors. Each one is a link, and the list it opens shows the same number:
  In library opens the Books page filtered to In library, Wanted opens the
  Wanted page, Authors opens the Authors list.
- **Formats on disk**: how many books you hold as ebook only, audiobook only,
  or both.
- **Added per month**: the last 24 months, by the month a book's first file
  arrived. Adding an author does not count here; only a file does.
- **Nearly complete series**: the series you are closest to finishing, with
  how many books each one is missing. When enhanced Hardcover is on, a linked
  series counts the books Hardcover knows about, as the Series page does.
  A dual format book with only one format on disk counts as owned, as on the
  Series page, so the Series complete figure matches that page's Complete
  filter.
- **Top authors** and **Recently added** covers. Recently added is ordered by
  when a book's newest file arrived, so refreshing an old book's metadata
  does not bring it back to the front.
- **Your year in collecting**: a recap of one calendar year (UTC), picked
  from a year menu that starts at your first acquisition. It defaults to this
  year, or to last year during January. It shows how many books you added,
  how many ebooks and audiobooks, the series you completed, the authors you
  collected most and a few covers. A book belongs to the year its first file
  arrived, so a new format for a book you already had does not count again;
  a book that got both formats in the same year counts under each format. A
  series counts as completed in the year its last missing book arrived.
  Dating by file has two quirks, shared with Added per month: if your
  install is older than the change that started tracking files one by one
  (migration 028), everything you had before it shows as added in the year
  you upgraded; and deleting a book's files and importing them again moves
  the book to the year of the new import.
  **Create image** draws a 1080 by 1350 picture of the recap in your browser,
  in your theme and accent colours, and **Download image** saves it as
  `bindery-<year>.png`. The image is made on your device and nothing is
  uploaded or published; sharing it is up to you.

"In the library" means what it means on the Books page: an imported book, or a
dual format book with one of its formats on disk (which also stays on the
Wanted list until the other format arrives). Excluded books count nowhere.
With multi user tenancy on, each user sees figures for their own books and
unowned ones. The figures can lag a change by up to two minutes.

### Hiding pages from the navigation

**Settings, General, Appearance, Navigation** has a **Show in navigation**
checkbox for Dashboard, Import, Calendar and Discover. Untick one and its link
leaves the top bar and the mobile menu straight away. The page still opens
from its address. The choice is saved in this browser only, so a phone and a
desktop can differ. Library, Activity and Settings cannot be hidden.

---

## Keyboard and screen readers

The app pages, the sign in page and the setup page start with a **Skip to
content** link. The brief loading screen shown while a page loads does not have
one. The link stays hidden until it has focus: it is the first Tab stop on the
app pages, and on the sign in page, where the Username field has focus when the
page opens, **Shift+Tab** reaches it. Pressing **Enter** on it moves focus to the
page content, so you do not have to Tab through the header first, and the
address and the browser history stay as they were. On the sign in page a failed
attempt is read out by a screen reader, and the Username and Password fields are
marked invalid and linked to the message.

## Where settings live

General used to be one long page. It is now four, each with a one line
description under it:

| Tab | What is on it | Who sees it |
|---|---|---|
| **General** | Appearance (theme, accent colour, language and which pages show in the navigation) and Security (sign in mode, API key, password, OIDC) | Everyone |
| **File Naming** | Import mode, content checks, drop folders, import source folders, the metadata.opf sidecar and the naming templates | Admins |
| **Storage** | The download and library folders and their health, the database check, Scan Library, Reorganize Library and the pointer to Root Folders | Admins |
| **Schedules** | Reject releases by title words, preferred language, the search, Hardcover sync, library scan, release discovery and series check intervals | Admins |

File Naming and Storage sit under Library in the sidebar, Schedules under
System. An old link such as `/settings?tab=general#import.mode` still works:
the setting key in the link decides the tab, so it opens File Naming and lands
on that field.

Each entry in the Settings sidebar is a real link to `/settings?tab=<name>`.
You can middle click it, ctrl or cmd click it, or use your browser's copy link
to open a tab in a new browser tab. A plain click still switches the tab in
place. On a phone the sidebar is a select, which has no links.

### Appearance

Appearance has three choices, all kept in your browser rather than on the
server, so each person and each device can pick their own:

- **Theme**: light or dark. The first visit follows your OS preference.
- **Accent colour**: emerald (the default), blue, violet or fuchsia. It
  recolours primary buttons, accent links, selected items, selected table rows
  and focus rings. Status colours do not follow it: success stays green,
  warnings amber and errors red, so a colour still means the same thing
  whatever you pick. That is also why there is no amber, orange or red
  preset. Every preset is checked for WCAG AA contrast in both themes.
- **Language**: the interface language, or System to follow the browser.

## How Settings save

Settings follow one rule, and every save tells you the result.

- **Choices save at once.** A select, a toggle, a radio or a button like the
  Import Mode choices saves the moment you change it.
- **Text saves when you finish typing.** A folder path, a naming template, an
  API key, a URL or a list of words has no Save button (the Calibre plugin
  connection, below, is the exception). It saves when you leave
  the field or press Enter (Ctrl+Enter in a box that takes several lines),
  and only if you changed it and it is valid. Nothing is saved while you type,
  so a half typed path or key is never stored. While the value differs from the
  saved one the field says "Unsaved" under it. Press Esc to put the saved value
  back without saving. A naming template that is not valid is not saved and
  stays marked as unsaved, with the reason shown under it.
- **Keys and tokens** follow the same rule. They are never shown again after
  they are saved, the box empties, and an empty box is never sent, so tabbing
  through it cannot wipe a saved key. The Hardcover token and the Google Books
  key each show whether one is saved, with a **Clear** button when it is.
- **Test and Clear do not save what you typed.** A token or key box and its
  **Test** and **Clear** buttons count as one: moving onto a button saves
  nothing, and the text saves when you move on past all of them (or press Enter
  in the box). **Test** on the Hardcover token tries the typed value without
  storing it. If the test fails, or a Clear is refused, the saved one is
  untouched and only Enter in the box saves what you typed. With an empty box
  the saved value is tested.
- **The Calibre plugin connection has a Save button.** Plugin URL, API key and
  Push path remap are the exception to saving as you go: nothing there is saved
  until you press **Save** (or Enter in one of the three boxes). Save sends only
  what you changed, one at a time, the URL first, and stops at the first one
  that fails. Saving a new URL removes the saved API key, so enter the key with
  it. An empty key box keeps the saved key. A key cannot be saved or tested with
  an empty URL box, and saving an emptied URL removes the saved key too. Esc
  does nothing in these three boxes: **Cancel** drops what you typed, and so
  does changing the mode or transport, or leaving the tab, as in the indexer and
  download client forms. **Test connection** tries the typed URL and key without
  storing them. It does not try a typed path remap.
- **The saved plugin key stays with the saved URL.** Test connection on a
  Plugin URL you have typed but not saved does not send the saved API key
  there. Type the key in the API key box to test that URL with it, then press
  **Save** to keep both.
- **Leaving the page.** If you switch tab or page while the cursor is in a field
  you changed, a valid value is saved on the way out. A value that is not valid
  is dropped, and so is a key or token: a half pasted secret is not sent.
- **Screen readers** hear "Unsaved" once when a field starts to differ from the
  saved value, and "not valid" if it cannot be saved, along with the toast.

Either way a short message appears in the bottom corner, such as "Import Mode
set to External" or "Drop folder saved", and a red "Couldn't save ..." message
if the request failed, so you no longer need to reload the page to check that a
change stuck. The message names the setting and never the value. Messages
stack, up to five at a time, rather than replacing each other, so a failure is
never hidden by a later success. Clear, Reset to default and removing an
unrecognised key on the Advanced tab confirm the same way.

When a choice fails to save, the control goes back to the value that is actually
saved. When a text field fails to save, because the request failed or the server
refused the value, what you typed stays in the box and is marked unsaved: press
Enter to try again, or Esc to go back to the saved value. Bindery does not send
that same text again just because you leave the field or the page. A field that
is hidden while its text is unsaved shows the saved value when it comes back.
The reason
the server gave stays under the field where it has one. Latest book count follows the same rule and says so beside the
field if the number is not valid.

A value Bindery would refuse says why under the box and is not sent: a number
outside its range (Log retention takes 1 to 365 days), a folder or file path
that is not absolute (on Windows it needs a drive letter or a UNC share, so
`/books` is not enough there), or a per track audiobook template with no `{Part}`. A
number saved by an earlier version outside its range stays visible with a note
asking for a new one. The per track audiobook template shows a preview of the
first track's file name, like the other naming templates.

Forms that only make sense as a whole keep a **Save** button: adding or editing
an indexer, a download client, a notification, a quality or metadata profile, a
connection to Audiobookshelf, BookOrbit or Grimmory, and an OIDC provider.
A host, port and credentials are only valid together, so they are saved together.

## Soulseek results in interactive search

If you have added a slskd client in **Settings, Download Clients** and left it
enabled, interactive search also searches Soulseek. This is opt in: with no
enabled slskd client, nothing is sent to Soulseek. The automatic search for
wanted books never uses it.

- A Soulseek result sits in the same list as your indexer results and goes
  through the same ranking and filtering. It has a **Soulseek** badge, the
  user name of the peer, how many files that peer offers in the folder, and
  either **free slot** (the peer would start sending at once) or the length of
  its queue.
- One result is one book from one peer in one format, so a peer who shares an
  EPUB and a PDF of the same book shows two results. An e-book is one file, so
  a folder named for an author that holds three e-books shows three results,
  one per book. An audiobook folder is one result named after the folder, and
  the `CD1`, `Disc 2` and `Part 3` folders inside it count as that book's own,
  listed in disc order. When Bindery cannot tell that a folder holds several
  books, it shows the folder as one result, as it always did. It splits a folder
  only when the book you searched for makes it clear: a folder of mp3 files named
  for the author and not for the title (`Frank Herbert` holding `Dune.mp3` and
  `Dune Messiah.mp3`), or several m4b or m4a files with different names, which
  are normally one book each. Chapters with their own titles stay one result, and so do files whose names
  differ only by a part or disc marker, spelled out or not (`Dune Part One`,
  `Dune Part Two`, `Disc A`, `Pt II`). Volumes of a series (`Dune Vol 1`, `Dune Vol 2`) stay separate results. The one case Bindery cannot tell apart is
  an author folder that holds a single book as titled chapters (`The Spice.mp3`,
  `The Worm.mp3`): it shows as separate results, one per file. A part marker it
  does not recognise can also make the halves of one book show as separate
  results, so check the file list. A numbered list of different books in one folder
  (`01 - Dune.mp3`, `02 - Dune Messiah.mp3`) still shows as one result named
  after the folder, so check the file list before grabbing it. Bindery reads the
  format from the file extension and leaves out files that are not books or
  audiobooks. One peer shows at most 25 results.
- Peers write "Author - Title" and "Title - Author" about equally often.
  Bindery tells them apart by the book you searched for, and when a name does
  not match that book it leaves the author and title blank instead of
  guessing. The result's own title always shows the full name the peer used.
- Discs that cannot be downloaded into one folder without mixing up their files
  (both have `01.mp3`, or both start their tracks at 01) show as one result per
  disc, named with the disc folder, for example
  `Project Hail Mary - Andy Weir (CD1) [MP3]`. Each of those results is only
  part of the book.
- **Grab works on these results**, the same button as for any other result.
  Grabbing is by hand only: the automatic search for wanted books never uses
  Soulseek and never grabs from it. Auto grab is not included.
- The Queue shows a Soulseek download with the peer's name and where it stands,
  for example "Queued in alice's upload queue (position 4)" while it waits,
  then how many files are done. A download is complete only when every file
  arrived. If one file fails, the whole download fails and the rest is cleaned
  up, and you can pick another result. A download that sits queued for 30
  minutes (change it with `slskd.queue_stall_minutes` in **Settings, Advanced**,
  5 to 1440 minutes), or stops receiving bytes for 10 minutes, is cancelled and failed the
  same way. Removing it from the Queue cancels it in slskd.
- Files from peers are checked in block mode when they are imported. An EPUB or
  Kindle file that will not open, one that is a different book, audiobook tags
  for another book, the wrong format, or a language your profile does not allow
  is refused, blocklisted and left for Match to book. A content check you set
  to off stays off. PDF has no content check, so a PDF only has to be the
  right format.
- slskd and Bindery must share the downloads volume, or the client's path remap
  must reach slskd's downloads folder, because Bindery imports from
  `bindery/<download id>/` inside it. See the
  [deployment guide](DEPLOYMENT.md#slskd-soulseek).
- A search usually takes about 15 seconds longer while slskd waits for peers,
  and slskd runs only one search at a time. Bindery waits at most 45 seconds
  for slskd by default, so the worst case is 45 extra seconds. Change it with
  `slskd.search_wait_seconds` in **Settings, Advanced** (5 to 50 seconds). A hung slskd can add up to 13 seconds to the wait of the request that waits for it, so keep it
  at 45 or less if Bindery sits behind a reverse proxy with a 60 second read
  timeout, which is the nginx default. Values above 45 need a longer proxy
  timeout. When the wait runs out, Bindery stops the search in slskd and shows the results
  peers had already sent. If slskd gave nothing in time you get your indexer
  results without Soulseek, and the search debug view lists slskd as timed out.
- On the book page, the Wanted page and the Search page your indexer results show as soon as
  they are ready, without waiting for slskd. While slskd is still searching, a
  line under the results says "Still searching Soulseek". When slskd answers,
  its results are added below the ones already shown. Rows you can already see
  never move, so a Grab button does not slide away as you reach for it, and the
  Soulseek results are ranked among themselves, not mixed into the indexer
  rows. The book page lists up to 20 indexer rows and up to 20 Soulseek rows
  in each list. A source with more has its own button, such as "Show 8 more
  indexer results", that turns into Show fewer once opened (the Wanted page
  panel shows 10 of each), so a book with many indexer hits still shows its Soulseek
  results. If the Soulseek request fails, or on the book page and the Wanted page slskd reports an
  error or a timeout, a note under the results says the Soulseek results may
  be missing and the indexer results stay. The Search page cannot see slskd's
  own errors, so there a slskd timeout simply adds no rows (the debug view on
  the book page lists it). Starting another search, or leaving the page, cancels the one
  still waiting on slskd. On the Wanted page that includes searching another
  book.
- The title and the author's last name leave your machine as search text on the
  Soulseek network. See the privacy note in the
  [deployment guide](DEPLOYMENT.md#slskd-soulseek).

## Reading a setting without opening it

Under the label of each setting that holds a choice, a switch or a value, a
quiet line starts with "Current:" and shows what is set right now, for example
"Current: Hardlink" under Import Mode or "Current: Default (12 hours)" under the
wanted search interval. You can read your setup down the page without touching
a control. The line is the same state the control shows, so it changes the
moment a save lands and goes back with the control if a save fails. When
nothing is stored it says "Not set", or "Default (...)" with the value Bindery
uses instead. Choices show their name and not the stored key, a long folder
path is cut to one line (hover it to read the whole path), and a secret such as
an API key or token never shows its value, only "Set" or "Not set". Text fields
are left out on purpose, because what you have typed is not saved until you
leave the field and the line would otherwise show something that is not true. A saved
URL never shows a user name or password, only its host and path. The Edit Author
dialog has the same line under its profile, root folder and monitor fields, but
it shows what is saved for that author, not what you are picking: it stays put
while you change a field and shows the new value the next time you open the
dialog after pressing Save.

## Finding a setting when you do not know its tab

The search box at the top of Settings matches tab names, section headings and
individual settings, in your language. A setting is found by its label, by its
setting key (so a key quoted in these docs or in a support thread finds its
field), or by a word from its help text once you have typed three letters or
more. Admins also get the key of any registered setting that has no field of its
own, which opens Advanced. Press `/` to jump to the box, type a few letters, then
use the arrow keys and Enter, or just tap a result. Enter on its own takes the
first one, and Escape clears the box. A tab result opens that tab, a heading
result also scrolls to the section, and a setting result scrolls to the field,
highlights it for a moment and puts the cursor in it. The list closes when you
click away, and says when more than eight things matched.

Every searchable setting has a link you can share. The setting key is the anchor,
so `/settings?tab=metadata#metadata.primary_provider` opens Metadata and lands on
the primary provider. Picking a result puts that link in the address bar. The
setting decides the tab, so a link whose `?tab=` names a different tab still
opens the right one and keeps the anchor. A
setting that only appears while another option is on, such as the Calibre plugin
URL, is found by search but the link has nothing to land on until that option is
set.

Not searchable yet: the profile forms on the Quality tab and the fields of the
Audiobookshelf, BookOrbit, Grimmory, Media Servers, Import and Notifications tabs, which save
through their own forms rather than as stored settings, and rows you created yourself (individual indexers, download
clients, notification targets). Those are found through their tab or section.
Non admins are only offered the tabs, sections and settings they can see: the
admin tabs that used to be sections of General (File Naming, Storage and Schedules) are left out for
them, and a link to an admin setting does nothing for them.

## Settings most people never touch

The curated Settings tabs hold the things nearly every install cares about. Behind
them Bindery stores its whole configuration as plain key/value rows, and
**Settings, Advanced** shows all of them: the key, what it holds, its default, the
values it accepts, and whether the change takes effect now or at the next restart.

Reach for it when a guide or an issue names a key rather than a screen, when you
want to confirm what an install has actually stored, or for the rare knob that
never earned a control of its own. Three things it will not let you do, all on
purpose:

- **Credentials are never shown.** An API key or a session secret is stored, not
  displayed, and the ones with their own screen are only editable there.
- **Rows Bindery writes for itself are read only.** Resume points, last run
  timestamps and one shot guards are shown so you can see them, and hand editing
  them corrupts whatever wrote them.
- **Keys nothing reads are labelled as such**, rather than quietly accepting a
  value that changes nothing. A key Bindery does not recognise at all is flagged
  and can be removed.

Every entry carries its own description, in English, written where the setting is
defined rather than translated per language.

## Webhook delivery log

Settings, Notifications lists what was sent in the last 30 days under
**Delivery log**: the event, the target, whether it arrived, and for a failure
why and when the next try is. Tick **Problems only** to see only what failed or
has been waiting. A send that keeps failing is retried for about seven hours
and then given up on. Anything still unsent after 24 hours is given up on too,
each target keeps at most 500 waiting events, and turning a target off gives up
what is waiting for it.

---

## What Bindery deliberately does not do

Knowing the edges saves time:

- **Track reading.** No read/unread, progress, or ratings of your own. Bindery
  shows the community rating the metadata provider supplies (on the book page,
  in the Books and author tables and grids, and in Add to library; the Books
  table sorts by it, unrated books last), but does not record yours. Bindery acquires
  and organises; Audiobookshelf, Hardcover, or your reader do consumption.
- **Identify arbitrary releases.** No release-first flow (see the top of this
  page).
- **Watch input folders.** Rule 3. (The *drop folder* setting is the reverse:
  an output copy for a sibling tool to ingest.)
- **Create download-client categories.** Make the category in the client
  first.
- **Chase audiobook format upgrades.** Ebook upgrades exist, off by default
  (see Ebook format upgrades).
- **Per-user root folders.** Multi-user tenancy scopes authors, books, and
  downloads per user; root folders stay a shared, admin-managed pool
  ([multi-user.md](multi-user.md)).
- **Serve linked files.** Linked *folders* work for imports and downloads: a
  library root reached through a symlink or bind mount, or an author folder
  linked to another disk (`/books/Author -> /mnt/disk2/Author`), is written
  through on import and followed when serving a book, including when it
  points outside your library folders, because only you can create one.
  Deleting a book or author with its files is the exception: it only removes
  files that resolve to a place inside your library folders, so files behind
  a linked folder that points elsewhere stay on disk (the log says
  `path containment: refusing to delete file`) and the book is still removed
  from Bindery. If you link author folders to another disk, add the link
  target as an extra root folder (Settings, Root Folders), or deleting a book
  there leaves its files behind.
  Library Scan follows a library or audiobook folder that is itself a symlink
  and records the books under the path you configured, but it does not
  descend into a linked folder *inside* it, so books under a linked author
  folder are not found by a scan. A bind mount is not a link and scans
  normally. A linked *file* is
  not a book file: imports place regular files only (a symlink inside a
  download never lands in your library, and a download folder that is itself
  a symlink is refused in every import mode, including the drop folder
  handoff; a file the download client lists that sits behind a symlinked
  folder resolving outside the download is skipped), Library Scan and the
  Audiobookshelf import do not attach one to a book, and downloads (browser,
  OPDS, the Calibre bridge) refuse to serve one. An audiobook zip leaves out
  any link inside the book folder, file or folder. Replace a linked file with
  the file itself. Reorganize moves your own links along unchanged.

## Quick answers

**I added one author and now have 100+ wanted books.**
Monitor mode *All books* on a prolific author. Bulk-select on the author page
and Unmonitor or Exclude. Before adding more, pick a different mode on the Add
Author dialog (it shows how many books will arrive and what will be searched
for), or change the default in Settings → Metadata Profiles → Library
Defaults. *None* lists the catalogue and searches for nothing. *Future books
only* searches only for unreleased titles, and with scheduled discovery turned
on new releases join the list on their own
([New releases arrive on their own](#new-releases-arrive-on-their-own)).

**Scan Library sees my files but imports nothing.**
Rule 1: the catalogue is empty or the authors don't exist yet. Populate
first ([Bringing in an existing library](#bringing-in-an-existing-library)),
then scan, or adopt the books from **Import → In your library**
([Adopting files](#adopting-files-already-in-your-library)).

**I moved my files and a book still shows the old path.**
Fixed (#2186). A book now shows whichever of its tracked files still exists,
and a **Scan Library** run repairs books that were already stuck on a dead
path. The old entry stays listed under the book's **Files**; **Forget this
file** clears it without touching the disk. Use **Rename files** rather than
moving things by hand and it never happens
([Restyling files you already have](#restyling-files-you-already-have)).

**Many files were deleted outside Bindery and the books still show as
imported.** Admins can clear them in one go under **Settings, General, Forget
missing files** (#4516). Pick ebooks, audiobooks or both and press **Check**:
Bindery counts the tracked files that no longer exist, shows examples, and
changes nothing. **Forget** then drops those entries and never deletes
anything on disk.

Read this before you confirm: a book that then lacks a monitored format goes
back to **Wanted**, and Bindery searches for every monitored Wanted book and
may download a replacement. That includes a book with both formats that keeps
one of them but loses the other. The check tells you how many books return to
Wanted and how many of those are monitored; unmonitor the ones you do not want
replaced first. Skipped and excluded books keep their status. Each book gets
one history entry, written as its entries are dropped.

It fails toward keeping entries. An entry is forgotten only when the file is
confirmed absent: a file that exists, a dangling symlink, a name that differs
only in case or Unicode form, and any error other than "not found" all keep
it. It refuses, and lists the folder, when a library folder that holds missing
files is itself missing, unreadable or empty (an unmounted share looks exactly
like a deleted library), and likewise when the first folder below it (for
example `/books/audio`) is empty or a symlink that leads nowhere, as an
unmounted drive often is. Some folders are listed for you to confirm instead:
a first level folder that no longer exists, and one that exists but holds none
of its tracked files (only `.DS_Store`, `Thumbs.db` or empty folders, which is
what a mount point or a half synced placeholder looks like). A removed author
folder and a drive that is not mounted look the same, so the check shows the
whole list, scrollable, with its count, and the confirm applies to exactly that
list. A folder that still holds some of its tracked files does not need
confirming, however many of its other files are missing, and a file of either
format counts: a missing ebook beside an audiobook that is still there is
forgotten without confirmation. A drive mounted one level deeper, such as
`Author/ebooks`, is not detected. Each entry is checked again just
before it is dropped, so a root or first level folder that goes away or empties
mid run stops it, and the
confirm only applies to exactly the entries the check counted. Files outside
every configured library folder are left alone, and one run handles at most
5000 files. A network share that hangs, such as a hard mounted NFS, cannot be
interrupted by Bindery: the request waits until the mount answers. The same
action is available through `POST /api/v1/library/forget-missing`.

**I added one book and got the author's whole back catalogue.**
Fixed (#1816). Adding one book adds one book; a refresh only adds
newly-discovered works for an author you monitor and have set to take new
items (#1815). Rows an older version pulled in are ordinary books — bulk-select
them on the author page and Delete or Exclude.

**I deleted books I don't want and they came back.**
Delete is undone by the next metadata refresh, for an author still set to take
new items. It is not undone for an author you unmonitored or set to *Don't add
them* — including one whose books you deleted all of. Use **Exclude** if you
want the book gone regardless of how the author is monitored later.

**An author is filed under the wrong letter.**
The Authors list sorts by sort name, the display name rewritten as "Last,
First" ([How author names are filed](#how-author-names-are-filed)). Particles
are settled by case, so a lowercase `van` files under the word after it and a
capitalised `Van` files under V. There is no field to correct it by hand; a
metadata refresh takes the provider's own sort name when it has one. The two
**First name** entries in the Sort menu order by display name instead.

**A book is on hardcover.app but doesn't show up in search.**
No Hardcover token configured — set one in Settings → API Keys.
([troubleshooting](Troubleshooting-Wiki.md))

**The torrent finished ages ago but never imported.**
Check the Queue for the error. Usual causes: category mismatch, the client
and Bindery seeing the same storage at different paths (set a **path remap**
on the download client), or files the container can't read. **Retry import**
after fixing. ([troubleshooting](Troubleshooting-Wiki.md))

**A red "Imports have a problem right now" notice shows on the Authors page.**
Bindery has imported at least one download before (a `bookImported` or
`downloadFolderImported` history event), but right now it cannot. The notice is
shown to admins only and says which area to look at:

- a folder Bindery imports into is missing or not writable: each root folder, or
  the library folder when you have no root folders (plus the audiobook folder
  when set);
- a download folder is missing or not readable. Only readability is required,
  so a read only download folder used in copy mode is fine. This check is
  skipped when a path remap is set, globally or on an enabled client, and for an
  empty download folder (the Windows default);
- no enabled indexer;
- no enabled download client;
- every enabled download client failed its last health check (unreachable, or
  its download folder is not readable).

Folders are checked without writing anything (no probe files), at most every 30
seconds. The notice never names a folder path; the Settings page it links to
does. Limits worth knowing:

- **It needs two views.** A problem has to be seen for two minutes before the
  notice appears. The page checks when it opens and again when you return to
  the tab (at most once a minute), not on a timer. So the first view after a
  restart, or the first view of a new problem, only starts the clock; the notice
  shows on a view at least two minutes later (a reload or switching back to the
  tab). If more than ten minutes pass between views the clock starts over, and a
  user who stays on one page the whole time sees nothing.
- **Client health is slow.** It is the stored result of the 15 minute periodic
  check. A client that restarted for a moment can show red for up to about 15
  minutes after the two minute wait, and a fix takes as long to clear. The
  message says the client could not be reached or its download folder is not
  readable, because the check cannot tell which.
- **A hung mount reports nothing.** If a network mount never answers its first
  check, there is no earlier result to fall back on, so nothing is reported
  until it answers.
- **One folder is enough.** A single unavailable root folder (an external drive
  you took offline on purpose) raises the notice even though imports into your
  other root folders still work. The message says one library or download folder
  is not available, not that everything is blocked.
- On Windows only the folder's existence and that it can be opened are checked,
  not whether it is writable.

Installs that never imported a download, such as ones that only scan an
existing library or use Calibre or Audiobookshelf, are not nagged.
(`GET /api/v1/system/setup-state` carries `blocked`, `blockedArea` and
`blockedReason` for admins.)

Before the first import, the Setup progress strip on the Authors page and the
setup banner ask admins to add a root folder when there is nowhere for imports
to go: no root folder, and the folder BINDERY_LIBRARY_DIR points at is missing
or not writable. Mounting that folder is just as good as adding a root folder.

**My browser can reach qBittorrent but Bindery's Test fails.**
In Docker, `localhost` inside Bindery's container is Bindery, not the client —
use the service name or LAN IP. Also check for qBittorrent's persisted IP ban
after failed logins. Note the image is distroless: there is no shell to debug
from inside the container. Settings → Download Clients → **Diagnose** walks the
connection, the category, the save path, the path remap and the hardlink check
and names the first thing to fix. Copy report leaves out the host, port and
username, so it is safe to paste into an issue.

**Bindery is behind my VPN and metadata broke.**
OpenLibrary blocks many VPN/datacenter IPs. Keep the torrent client behind the VPN.
Bindery needs to reach whatever you configured as an indexer, and it fetches
each .torrent or NZB itself before handing it to the client, so if your indexers
are direct Newznab or Torznab endpoints rather than Prowlarr, Bindery reaches
them too. Gluetun users: allow LAN with
`FIREWALL_OUTBOUND_SUBNETS`, or ABS/Calibre connections will time out.

**The book has my ebook but still shows as not done.**
Its media type is *Both*, so it also wants the audiobook (each format has its
own lifecycle). Set the book to *Ebook* on the Books page, or set the default
media type — and optionally the "restrict new books" flag — in Settings →
Metadata Profiles → Library Defaults.

How it got to *Both* without you asking is worth knowing if you are on an older
release. An author refresh merges two catalogue records for one work into a
single dual-format row, so that one book does not become two, and up to 1.32.1
it did that even to books already on disk. One reporter had a routine refresh
flip 29 owned books in a single run. It no longer touches the format of a book
that already has its file (#2096); a book nobody has yet still merges, which is
what the merge is for. Books already widened keep their media type, so set those
back by hand and the status follows.

**Hardlinks "don't work".**
Rule 5 — separate mounts. One shared parent mount, then `auto` or `hardlink`
mode.

**Where do I drop files for Bindery to pick up?**
Nowhere (rule 3). Use **Import** (`/import`) for files it didn't download:
**From a folder** for files elsewhere, **In your library** for files a library
scan found but could not match.

**Test connection says the Calibre container cannot see my library path.**
Calibre cannot open the path your **Push path remap** produces. With Calibre
on a Windows desktop, the right side of the remap must be the share address,
for example `/books:\\nas\media\books`, not a mapped drive letter: a mapped
drive belongs to one logon session and the running Calibre may not see it.
Check the share opens in Explorer on that PC
([step 1 of the Windows runbook](Calibre-Windows-Desktop-Wiki.md#1-find-the-share-address-calibre-can-open)).
For a desktop Calibre, pull mode avoids the share altogether
([Set up pull](Calibre-Windows-Desktop-Wiki.md#set-up-pull)).

**Pushing to Calibre fails with `[Errno 22] Invalid argument`.**
The path starts with `\\?\\\` and is over about 200 characters: Calibre
builds an invalid long path for a network share. Bindery Bridge 0.6.1 works
around it. Upgrade the plugin, restart Calibre, and click **Retry failed**
under **Delivery queue** on the Calibre tab
([troubleshooting](Calibre-Windows-Desktop-Wiki.md#troubleshooting)).

**Push all says a book is already in Calibre, but it has no file there.**
An earlier failed add left an empty record, and the next push matched it.
Bindery Bridge 0.6.2 removes the record when an add fails and attaches the
file on the next push. Upgrade and restart Calibre. Bindery has recorded
those books as delivered, so click **Reset delivery state** on the Calibre
tab and then run **Push all to Calibre**
([troubleshooting](Calibre-Windows-Desktop-Wiki.md#troubleshooting)).

**Calibre says `Cannot determine book format from extension` with a folder.**
Bindery recorded a folder as the book's ebook file, and Calibre cannot add a
folder. Fix the book in Bindery rather than the plugin: check its **Files**,
use **Forget this file** on the wrong entry and import the right ebook. In the
case this came from, the folder held an audiobook of a different book.

**Books imported while Calibre was closed have not reached it yet.**
They are waiting. Bindery queues every imported ebook and delivers it when
Calibre is reachable: with the push transport within about a minute of
Calibre running again, with pull at the plugin's next check, 60 seconds by
default. A book Calibre rejects is retried after 1 minute, 5 minutes, 15
minutes, 1 hour, 6 hours and then daily, and marked failed after 8 attempts.
The **Delivery queue** section of the Calibre tab shows how many are waiting,
delivered and failed, and each failed book with its error; the book's own
page shows **Waiting for Calibre**, **In Calibre** or **Calibre failed**.

**Running Push all to Calibre again does not fix failed books.**
Expected. Push all only queues books the queue does not hold yet, so it never
resends a delivered book and leaves failed ones alone. Fix the cause shown in
**Failed deliveries** on the Calibre tab, then click **Retry failed**
([the delivery queue](Calibre-Windows-Desktop-Wiki.md#watch-the-delivery-queue)).

**Calibre never picks up new books in pull mode.**
Open the plugin's **Customize** dialog in Calibre and read **Pull status**.
"Bindery is set to push" means **Transport** on the Calibre tab is still
Push. "Bindery rejected the API key" means the keys differ, and the plugin
then waits an hour; click OK in the dialog to retry at once. "Paused: a
different library is open" means Calibre has another library open than the
one pull was turned on in. On Bindery's side, the **Delivery queue** panel
says when Calibre last checked in
([pull troubleshooting](Calibre-Windows-Desktop-Wiki.md#pull-troubleshooting)).

**Every request from the Calibre plugin takes about 20 seconds.**
The plugin's **Bindery URL** says `localhost` and Bindery runs in WSL or
Docker Desktop on the same Windows PC. Windows tries IPv6 `::1` first, the
forwarding drops it silently, and the fallback to IPv4 takes about 21
seconds. Use `127.0.0.1` or the machine's address instead
([pull troubleshooting](Calibre-Windows-Desktop-Wiki.md#pull-troubleshooting)).

**Only one format of a book reached Calibre.**
Bindery sends every ebook format of a book to the same Calibre record, which
needs Bindery Bridge 0.7.0 or later. With an older plugin the first format
arrives and the rest are skipped with the reason `bridge cannot add a second
format; update the Calibre plugin to 0.7.0`. Update the plugin and restart
Calibre; Bindery then delivers the skipped formats on its own
([Calibre integration](Calibre-Integration-Wiki.md#deliveries-are-queued-and-retried)).

**Audiobooks never appear in Calibre.**
Expected. The Calibre write integration sends ebooks only, and **Push all to
Calibre** lists an audiobook with no ebook under Skipped. Use Audiobookshelf
for audiobooks
([Calibre integration](Calibre-Integration-Wiki.md#troubleshooting)).

**How do I get books onto a Kobo?**
Through Calibre: connect the Kobo by USB and use **Send to device**. Kobo
renders KEPUB better than EPUB; recent Calibre converts to it, and the
KoboTouchExtended plugin adds it if yours does not
([Windows runbook](Calibre-Windows-Desktop-Wiki.md#get-books-onto-a-kobo)).

---

More depth: [QUICKSTART.md](QUICKSTART.md) ·
[DEPLOYMENT.md](DEPLOYMENT.md) ·
[Storage & hardlinks](Storage-And-Hardlinks-Wiki.md) ·
[Troubleshooting](Troubleshooting-Wiki.md) ·
[Migrating from Readarr](Migrating-From-Readarr-Wiki.md) ·
[ABS import](ABS-Import-Wiki.md) ·
[Calibre on Windows](Calibre-Windows-Desktop-Wiki.md) ·
[Multi-user](multi-user.md)
