# ABS Import Guide

This document is the single source of truth for the Audiobookshelf (ABS) import feature in Bindery.

It replaces the earlier phase-by-phase planning notes with one implementation-focused guide for contributors.

## Scope

The ABS importer lets an admin:

- configure one ABS source
- test API-key access and discover visible book libraries
- select one or more target book libraries from that source
- import ABS metadata into Bindery
- review import runs, dry-runs, rollback previews, and review/conflict items

The implementation is metadata-first and shared-filesystem-aware:

- Bindery imports catalog metadata and provenance first.
- If ABS-reported paths are visible under Bindery-managed storage, Bindery records them through the normal `book_files` path and status logic.
- If paths are missing or out of scope, the import still succeeds as metadata-only instead of failing the whole batch.

## What To Expect

The importer is designed to pull over the ABS catalog metadata it can read for each visible item rather than only creating empty placeholders. In practice that includes author, book, series, edition, provenance, and review/conflict state plus the main metadata fields Bindery tracks such as description, release date, genres, language, narrator, duration, ASIN, and media type.

Import quality depends heavily on ABS metadata quality. The more books you already have in Audiobookshelf with strong metadata, especially stable identifiers like ASINs, the better Bindery can match existing authors and books, avoid ambiguous title-only fallbacks, and keep the review queue small.

## Main Code Paths

Backend:

- [../internal/abs/client.go](../internal/abs/client.go): ABS HTTP client, auth, library and item fetches, retries, error decoding, and `bindery/<version>` user-agent handling
- [../internal/abs/enumerator.go](../internal/abs/enumerator.go): paged enumeration, checkpoint-aware traversal, detail-fetch fallback, and book-library validation
- [../internal/abs/importer.go](../internal/abs/importer.go): import orchestration, dry-run execution, progress, resume handling, and client construction
- [../internal/abs/import_author_matcher.go](../internal/abs/import_author_matcher.go): cached author and alias matching for an import run
- [../internal/abs/import_upserts.go](../internal/abs/import_upserts.go): author, book, series, edition, provenance, and review upserts
- [../internal/abs/import_hardcover_series.go](../internal/abs/import_hardcover_series.go): Hardcover series search, candidate selection, and catalog volume linking
- [../internal/abs/import_series_match_state.go](../internal/abs/import_series_match_state.go): recorded Hardcover series match outcomes and the skip rules built on them
- [../internal/abs/import_resume.go](../internal/abs/import_resume.go): per item progress for a source with no checkpoint of its own (BookOrbit)
- [../internal/abs/import_files.go](../internal/abs/import_files.go): path remaps, file visibility checks, and owned-state reconciliation
- [../internal/abs/import_conflicts.go](../internal/abs/import_conflicts.go): ABS versus upstream metadata merge and conflict recording
- [../internal/abs/import_rollback.go](../internal/abs/import_rollback.go): recent run hydration, rollback planning, rollback preview, and rollback execution
- [../internal/abs/import_snapshots.go](../internal/abs/import_snapshots.go): before/after entity snapshots used by rollback
- [../internal/abs/import_types.go](../internal/abs/import_types.go): import config, progress, run, rollback, and helper types
- [../internal/abs/import_utils.go](../internal/abs/import_utils.go): shared importer normalization and utility helpers
- [../internal/abs/types.go](../internal/abs/types.go): ABS response and normalized item types
- [../internal/api/abs.go](../internal/api/abs.go): config storage, explicit connection test, and book-library discovery
- [../internal/api/abs_import.go](../internal/api/abs_import.go): start, status, recent runs, rollback endpoints
- [../internal/api/abs_review.go](../internal/api/abs_review.go): review queue actions
- [../internal/api/abs_conflicts.go](../internal/api/abs_conflicts.go): conflict listing and source resolution

Persistence:

- [../internal/db/abs_imports.go](../internal/db/abs_imports.go): run, provenance, run-entity, and review repositories
- [../internal/db/abs_metadata_conflicts.go](../internal/db/abs_metadata_conflicts.go): conflict persistence
- [../internal/db/abs_series_match.go](../internal/db/abs_series_match.go): recorded series match outcomes
- [../internal/db/import_item_progress.go](../internal/db/import_item_progress.go): per item progress of a stopped run (BookOrbit only)
- [../internal/db/migrations/029_abs_imports.sql](../internal/db/migrations/029_abs_imports.sql)
- [../internal/db/migrations/030_abs_metadata_conflicts.sql](../internal/db/migrations/030_abs_metadata_conflicts.sql)
- [../internal/db/migrations/031_abs_import_run_tracking.sql](../internal/db/migrations/031_abs_import_run_tracking.sql)
- [../internal/db/migrations/032_abs_review_queue.sql](../internal/db/migrations/032_abs_review_queue.sql)
- [../internal/db/migrations/033_abs_review_resolution.sql](../internal/db/migrations/033_abs_review_resolution.sql)
- [../internal/db/migrations/111_abs_series_match_state.sql](../internal/db/migrations/111_abs_series_match_state.sql)
- [../internal/db/migrations/144_import_item_progress.sql](../internal/db/migrations/144_import_item_progress.sql)

Frontend:

- [../web/src/api/client.ts](../web/src/api/client.ts): ABS API client types and methods
- [../web/src/pages/settings/ABSTab.tsx](../web/src/pages/settings/ABSTab.tsx): ABS settings/import UI
- [../web/src/components/ABSAuthorConflictsPanel.tsx](../web/src/components/ABSAuthorConflictsPanel.tsx): author conflict review panel

Bootstrap:

- [../cmd/bindery/main.go](../cmd/bindery/main.go): repo wiring, importer construction, versioned user-agent wiring, and route registration

## Runtime Flow

1. An admin saves ABS settings under the `abs.*` keys. `PUT /api/v1/abs/config` normalizes and stores local settings without contacting ABS.
2. The UI can explicitly probe the ABS instance to validate auth and list accessible book libraries. Probes require a saved base URL and use either a request API-key override or the stored write-only key.
3. `POST /api/v1/abs/import` starts an async import using the stored config. The body is optional: `dryRun` previews, `libraryIds` narrows the run to a subset of the configured libraries (an id that is not configured is a `400`), and `full: true` ignores the recorded Hardcover series outcomes described under Hardcover Series Re-Match Skipping.
4. The importer processes selected libraries sequentially in saved order. Each library receives its own `abs_import_runs` row, source snapshot, checkpoint updates, summary, rollback scope, and provenance keyed by that library ID.
5. The importer validates that each selected library response is for a book library, rejects non-book items, and fetches detail payloads when list data is incomplete.
6. If a library import fails, the active run is marked failed and later libraries are not started. Completed earlier library runs remain intact.
7. Interrupted-run resume restarts at the checkpointed library and then continues the remaining saved libraries in order.
8. Each normalized ABS item is mapped into Bindery authors, books, series, editions, provenance, and optional review/conflict records.
9. Progress is exposed through `GET /api/v1/abs/import/status`.
10. Completed runs are persisted and surfaced through recent-runs and rollback endpoints.

## Hardcover Series Re-Match Skipping

With enhanced Hardcover enabled, every item used to be searched against Hardcover on every run, and an item with no ABS series searched on its own title. On a library of thousands that is one search per item per run (#2173). The importer now records the outcome per item in `abs_series_match_state` and skips the match when the record still applies:

- **matched**: the item was linked to a Hardcover series. It is skipped until its inputs change, with no expiry.
- **miss**: Hardcover was searched and nothing usable came back: no result, or several Hardcover series scoring too close to pick one. It is skipped for 30 days plus a per item offset of up to 7 days, then retried. A month because Hardcover gains series slowly and a nightly import would otherwise ask 30 times for one answer. The offset stops a first import from making every miss fall due on the same night.
- **ambiguous**: Hardcover gave one clear series, but Bindery could not tell which local series to link it to. This is about duplicates in your own library, not about the search, which is why it is kept apart from a miss. It happens on installs where the Calibre and ABS imports each created a row for the same series. When several local series share the title, the one that already holds the item's book is linked. The link stays ambiguous when none of them holds the book, or when the book is in more than one of them (both importers linked it). It is retried on the same schedule as a miss. After you merge the duplicate series, `full: true` retries it at once. Each failed series link is counted as `seriesLinkFailed` in the run's summary JSON (`GET /api/v1/abs/import/runs`) and on the `abs import complete` log line. The Settings page does not show it. The item itself still imports, so it is not counted as `failed`.
- **changed**: the record stores a hash of what the match reads (resolved author name, ABS title, the series names and sequences used as queries, the linked book id and a rule version). A different hash means the item matches again at once.
- **failed calls are not recorded**: a rate limited or erroring search says nothing about the item, so the next run retries it.
- **upgrading**: an item with no record is adopted as matched only when its own book already has the Hardcover provider and the item has a series membership whose series has a Hardcover link, so the upgrade does not cost one more full walk. A series link alone is not enough: a brand new volume joining a series a sibling already linked has the membership but not the Hardcover identity, so it matches normally.
- **dry runs** read the records but never write them, so a dry run omits the Hardcover part (series link, upstream merge, catalog linking) of every skipped item.
- **what a skip leaves out**: the upstream metadata merge and the late linking of other catalog volumes that a match performs also do not run for a skipped item, because both need a Hardcover call. A volume Hardcover adds to a series later is not linked, and upstream metadata is not re-merged, until the item changes, a miss expires, or you send `full: true`. `full: true` is the way to refresh.
- **`full: true`** on the import request bypasses the records for that run and rewrites them.

A re-run also leaves alone an author or book that is already linked to the primary metadata provider, so a library too big for one day's Hardcover quota moves on to new items instead of looking up the finished ones again (#4264). Authors and books on another provider, or still carrying the importer's placeholder id, are looked up as before. For a linked book a normal re-run no longer merges the provider's metadata or raises metadata conflicts: the item only fills the description, release date and language when the book has none, except a field whose conflict you settled for the ABS side, which still takes the ABS value. `full: true` looks everything up again and merges as before.

Limits: the hash covers Bindery's view of the inputs, not ABS `updatedAt` (which Bindery does not decode), so a change that does not touch those inputs does not re-match. A matched item whose series link a user later removes is not re-linked until it changes or a full run is requested. The per item series count in a run's results omits a skipped item's Hardcover series. A run limited with `libraryIds` replaces the single stored resume checkpoint, so an interrupted run of other libraries restarts from the beginning of its library, and it stamps `abs.last_import_at` like any run (nothing reads that setting).

## Per-Item Timeout

Each ABS item is imported under its own 10 minute deadline. A healthy item takes seconds, and even the largest upstream author catalogues (OpenLibrary returns at most 2,000 works per author) load in well under a minute, so the deadline only fires for an item whose upstream lookups never converge.

When it fires:

- the item is recorded as `failed` with the message `timed out after 10m0s and was skipped so the rest of the import could continue; changes made before the timeout were kept, import again to retry it`
- Bindery logs `abs import: item timed out, skipping it and continuing` at WARN with the run id, library id, item id, and title
- the import continues with the next item
- the checkpoint moves past the timed out item, so a restart resumes after it rather than back into it
- whatever the item wrote before the deadline stays in place, and importing again retries the item

Stopping the process while an item is in flight is different: the checkpoint stays on the previous item, so the resumed run retries the interrupted one instead of skipping it.

The deadline is a backstop. The stall that motivated it (#2578) came from the book title lookup, which matches an ABS title against the author's upstream works. It used to ask for the enriched catalogue, and building that runs a cover lookup for every work without a cover. For an author like Arthur Conan Doyle that meant thousands of rate limited requests inside one item, all logged at DEBUG. The lookup now uses the provider's plain works list, which is all a title match needs.

## Mapping Rules

### Authors

Resolution order:

1. `abs_provenance` lookup for the ABS author id. A link whose author no longer matches the ABS name is ignored as stale
2. `authors.foreign_id = abs:author:<library_id>:<author_id>`
3. exact case-insensitive match in `authors.name`
4. exact case-insensitive match in `author_aliases.name`
5. exact match after normalising initials, suffixes and "Last, First" order, against names and then aliases
6. fuzzy match on the evidence weight from `textutil.MatchAuthorName`, taken only when the best candidate clears the automatic threshold with a clear margin over the next one
7. create a new shared author

Steps 3 to 6 run in `findAuthorByName`. When one of them finds a match it cannot settle (several candidates, or one too weak to trust), the item goes to the review queue as an ambiguous author. The exception is an audiobook with an ASIN, which carries on and can create a new author.

Which aliases those steps honour is decided by `trustedAuthorAlias`, from the alias's source (`author_aliases.source_ol_id`):

- A source other than `abs` is honoured whatever the two names are. That is a provider id left by a merge or a relink, or `abs-review`, the mark on a name a person linked in the review queue. There is no rule for `abs-review` in the matcher: it is honoured because it is a source.
- No source, or the source `abs`, is honoured only while the alias still resembles the author's name (`textutil.StoredAuthorNameTrusted`, which also reads a one letter word as an initial).

The Calibre importer reads the same table and honours every alias that has a source (`aliasBindsAuthor` in `internal/calibre/importer.go`), so a name linked in the ABS review queue binds there as well.

#### Review choices

Resolving a review item onto an author whose name differs from the ABS name stores the ABS name as an alias of that author with the source `abs-review` (#4463). `resolve-author` writes it when the author already exists in Bindery, and the importer writes it at approval otherwise. The rule is `AuthorAliasRepo.SaveReviewChoice`:

- A later choice for the same name replaces an earlier one.
- The choice takes the name from another author when that author's alias is one no importer honours: no source, or the source `abs`, on a name that does not resemble its holder's. That alias is usually why the item was queued. The move is logged.
- The choice does not take a name another author holds under a provider source, or under a name that still resembles its holder (a Latin alias of an author written in another script counts). The item still imports to the chosen author, the alias stays where it is, and later imports of that name keep following it. The `resolve-author` response then carries `aliasConflict` (`name`, `authorId`, `authorName`), the review page shows a notice naming the other author, and the log has a warning. Removing the alias on that author's page before importing the item lets the choice be stored.

Migration 148 marks aliases stored before this existed, where an alias with no source has exactly the name of a review row that was resolved to the same author. It matches by exact name, so an alias spelled or cased differently from the review row stays on the name rule, and it does not merge second authors that were already created.

Imported/shared defaults:

- ABS-created rows are shared/global by default
- `owner_user_id` remains `NULL`
- `metadata_provider` is set to `audiobookshelf` for newly created rows

Secondary ABS authors are recorded as aliases where possible.

### Books

Resolution order:

1. `abs_provenance` lookup for the ABS item id
2. fallback `books.foreign_id = abs:book:<library_id>:<item_id>`, also found as a recorded book identifier after the book was relinked to an upstream id
3. existing book that already tracks one of the item's files in `book_files` (the ebook file or the audiobook folder, after `abs.path_remap`), whatever its title, when its author is the item's author (the same row, or a name that matches automatically) and it belongs to the same owner or to nobody. The book keeps its own author and title, on this import and on every later one through the link it records; the other fields are applied as for any match
4. existing book under the resolved author with the same normalized title
5. create a new shared book

Retitling an item in Audiobookshelf and importing again updates the same book through step 1 or 2. Step 3 covers a book Bindery had before the item was ever imported, such as one it downloaded itself under the provider's spelling of the title: the item is matched to it instead of becoming a second, wanted row beside the owned one.

Step 3 only fires when the file's book belongs to the same author as the item. When the file is already tracked on a book under a *different* author — the two systems spell the author differently, as in #4077 — the importer does not guess which spelling is right and does not create a duplicate: the item is parked in the review queue as an ambiguous book match, naming the book that holds the file, and no new author or book is created. The same applies when Bindery holds two copies of a book under different author spellings and the file sits on the copy the item's author does not match. The check only reaches books with no owner: an import carries no owner, so a file tracked on a book that belongs to a user is left to the normal flow. Once the user resolves the queued item — to the book's author, or to the book itself — approving it imports the book; the manual resolution is not second-guessed.

Important applied fields:

- title and sort title
- description when non-empty
- release date
- genres
- language
- narrator
- duration seconds
- ASIN
- media type

Media type is merged, and the merge only widens: an item exposing an epub next to
its audio files makes the book dual-format, and nothing narrows it back. Only the
formats an item actually exposes take part in that merge. ABS's library listing
sometimes omits an item's files, and the per-item detail fetch that would fill
them in can be skipped or fail; such an item says nothing about format, so it is
ignored here rather than read as an audiobook. Reading it as one used to widen an
ebook-only book to `both`, and because status is derived from the formats still
missing, the book was then demoted from imported back to wanted while its ebook
sat on disk and attached (#2169).

The importer distinguishes an *unmatched* item from an *ambiguous* one. When the local matcher finds nothing close, the item is unmatched: the book is created directly (step 5 above) and `enrichBook` performs a confidence-gated upstream lookup. Only an *ambiguous* match — a close-but-uncertain local candidate — is parked in the review queue rather than guessed. The same distinction applies to author resolution. An ISBN match that only a fallback provider returned while the primary was not answering is not relinked: the row keeps its current identity, the result carries a `book relink skipped` reason naming the provider that failed, and the next import retries. A primary that answered without the ISBN still lets the fallback's record through (#2237). When the title lookup finds several equally good works by the author (or several equally good authors for a name), nothing is guessed and the result says the book or author was "not linked to a metadata provider", with none picked. That line only appears for a book or author that has no provider identity yet. One that already has its own provider link is not waiting for a relink, so it says nothing. A dry run remembers the authors and books it would create, so a later item in the same run is matched against them as the real import matches the rows they become: a second item holding the same work (an ebook and an audiobook of one title) is counted as linked to the first book, its series membership is counted once, and an author spelled another way ("Austen, Jane" after "Jane Austen") is counted as linked to the author the first spelling would create. Where a dry run does less than the real import its counts are still estimates, for example the Hardcover part of an item it skips (see dry runs under Hardcover series matching above).

Fields the user locked (see [Metadata-Editing-Wiki.md](Metadata-Editing-Wiki.md)) are left alone on update. Since the recording-field locks, that includes narrator, duration and ASIN, which the import otherwise takes from ABS. Rolling back a run leaves a locked narrator, duration or ASIN alone, even when its value is still the one the run wrote; every other field rolls back as before, locked or not, because the upstream metadata merge can still overwrite it and rollback is the way back. The importer's book writes carry the `updated_at` guard, so a lock set while a run is in progress is kept. A write the guard refuses three times is skipped by the import and retried on the next run; during a rollback it counts as failed and the book keeps its provenance link, so the run can be rolled back again.

### Series

Resolution order:

1. `abs_provenance` lookup for the ABS series id
2. existing normalized-title series match
3. create a new series

Sequence metadata is written through `series_books` when ABS provides it.

### Editions

Each ABS item may upsert:

- one `ebook` edition
- one `audiobook` edition

Edition ids are deterministic and derived from library, item, and format so reruns stay idempotent.

## File Reconciliation

The importer does not create an ABS-only ownership model. It reuses Bindery's existing file and status logic.

Accepted paths:

- ebook ownership comes from `NormalizedLibraryItem.EbookPath`. That is `media.ebookFile` when ABS promoted a primary ebook; when the ABS library has **"Audiobooks only"** enabled ABS never promotes one, so the importer falls back to the item's supplementary ebook in `libraryFiles` (preferring `.epub`, matching ABS's own primary-ebook pick). When the item has audio files, supplement-class files (`.pdf`, `.txt`, `.rtf`, `.cbz`, `.cbr`) are skipped in that fallback, the same rule the library scanner applies, so a companion PDF beside an audiobook does not widen the book to both (#4794)
- audiobook ownership comes from the ABS item `Path`
- a path is only accepted when it resolves under a Bindery-visible library root

Effective roots can come from:

- `BINDERY_LIBRARY_DIR`
- `BINDERY_AUDIOBOOK_DIR`
- the author's explicit root folder
- `library.defaultRootFolderId`
- the author's explicit audiobook root folder (audiobooks only)
- `library.defaultAudiobookRootFolderId` (audiobooks only)

When a path is visible and valid, Bindery records it through the normal book-file write path. When it is not, the item remains metadata-only and contributes to pending/manual follow-up rather than failing the whole run.

When an item's files are left unattached, Bindery logs one line for that item, `abs import: item files not attached, imported metadata only`, carrying the item id, title, the reason, the roots accepted for that format (`ebookRoots`, `audiobookRoots`), and the configured `pathRemap`. It logs at INFO when the path is outside Bindery storage, missing from ABS metadata, or not matched by any `abs.path_remap` rule, and at WARN when the path is inside Bindery storage but cannot be read, which usually means a missing mount or a permission problem. The same reason is also in the item's result message.

`abs.path_remap` translates ABS paths into Bindery paths; it does not widen what Bindery accepts. A remapped path still has to sit under one of the effective roots above. For example, with ABS reporting `/audiobooks/...`, `abs.path_remap = /audiobooks:/abs-audiobooks`, and the ABS library mounted into Bindery at `/abs-audiobooks`, files are attached only when `/abs-audiobooks` is one of those roots or sits under one. Otherwise every item imports as metadata only, and the log line above says so with the roots it compared against. Keep in mind that `BINDERY_AUDIOBOOK_DIR` and root folders are also where Bindery places new downloads, so a read only mount is a poor fit for either.

So there are two ways forward. If you want Bindery to own those files, move the audiobooks onto storage Bindery manages as a root, writable, and accept that Bindery will rename and delete files there like any other library. If ABS should stay the owner of the files, leave the mount out of Bindery's roots and accept a metadata only import: the books, authors and series still arrive, and nothing on the ABS side is touched. A dry run logs `abs import: item files would not be attached (dry run)` instead, so you can check which of the two you are in before importing.

## Storage Model

Config is stored in existing settings rows for the single ABS source:

- `abs.base_url`
- `abs.api_key`
- `abs.library_id`
- `abs.library_ids`
- `abs.enabled`
- `abs.label`
- `abs.path_remap`

Two more rows hold run state, not config: `abs.import_checkpoint` (the resume checkpoint of the built in enumerator) and `abs.last_import_at`.

`abs.library_ids` stores the ordered selected library IDs as JSON. `abs.library_id` remains the compatibility field and mirrors the first selected library. When `abs.library_ids` is empty or missing, Bindery falls back to `abs.library_id`.

Saving config validates local syntax only. It does not authorize against ABS or verify selected library IDs; `POST /api/v1/abs/test`, `POST /api/v1/abs/libraries`, and import enumeration handle live ABS validation.

Run and provenance persistence adds these tables:

- `abs_import_runs`: batch envelope, status, config snapshot, checkpoint, summary
- `abs_import_run_entities`: per-entity outcomes for rollback and inspection
- `abs_provenance`: ABS-to-Bindery entity linkage
- `abs_review_queue`: deferred/manual review work
- `abs_metadata_conflicts`: source-choice conflicts between ABS and upstream metadata
- `abs_series_match_state`: the recorded Hardcover series match outcome per item
- `import_item_progress`: the items a stopped run already imported, for a source without a checkpoint (BookOrbit). Cleared when a run reaches the end

This gives the importer idempotent reruns, traceability, and rollback planning without overloading the generic settings store with run state.

## API Surface

Config and discovery:

- `GET /api/v1/abs/config`
- `PUT /api/v1/abs/config`: store normalized settings without a live ABS probe
- `POST /api/v1/abs/test`: authorize against ABS and return user/server/default-library details
- `POST /api/v1/abs/libraries`: list only accessible ABS libraries whose media type is `book`

Import and rollback:

- `POST /api/v1/abs/import`
- `GET /api/v1/abs/import/status`
- `GET /api/v1/abs/import/runs`: newest first, `?limit` (default 10, max 200) and `?offset`; one row per library
- `POST /api/v1/abs/import/runs/{runID}/rollback/preview`
- `POST /api/v1/abs/import/runs/{runID}/rollback`

Review and conflict handling:

- `GET /api/v1/abs/review`
- `POST /api/v1/abs/review/{id}/approve`
- `POST /api/v1/abs/review/{id}/resolve-author`
- `POST /api/v1/abs/review/{id}/resolve-book`
- `POST /api/v1/abs/review/{id}/dismiss`
- `POST /api/v1/abs/review/dismiss-run/{runID}`: dismiss every review item queued by one run
- `GET /api/v1/abs/conflicts`
- `POST /api/v1/abs/conflicts/{id}/resolve`

## Testing

Unit and handler coverage lives in:

- [../internal/abs/client_test.go](../internal/abs/client_test.go)
- [../internal/abs/contract_test.go](../internal/abs/contract_test.go)
- [../internal/abs/enumerator_test.go](../internal/abs/enumerator_test.go)
- [../internal/abs/importer_test.go](../internal/abs/importer_test.go)
- [../internal/api/abs_import_test.go](../internal/api/abs_import_test.go)
- [../internal/api/abs_review_test.go](../internal/api/abs_review_test.go)
- [../internal/api/abs_conflicts_test.go](../internal/api/abs_conflicts_test.go)

Pinned contract coverage lives in [../tests/abscontract](../tests/abscontract) and is exposed through `make abs-contract`.

Pinned baseline:

- `2.33.2`

Seeded scenarios:

- `single-file-audiobook`
- `folder-multi-file-audiobook`
- `ebook-only-item`
- `mixed-metadata-completeness`
- `series-linked-item`
- `permission-limited-account`

Covered behaviors:

- auth success and failure
- permission-scoped library listing
- paging and detail-fetch fallback
- dry-run behavior
- idempotent reruns
- checkpoint-aware resume behavior

## Other Sources On The Same Engine

The BookOrbit import (`internal/bookorbit`, [BookOrbit-Import.md](./BookOrbit-Import.md)) is a second `abs.Importer` fed from a different server. Five hooks make that possible, and none of them changes an Audiobookshelf run:

- `WithEnumerator` replaces the Audiobookshelf library walk with a function that yields `NormalizedLibraryItem` values from somewhere else.
- `WithRunSource` scopes `RunsPage` to one `source_id`, so each source lists only its own rows from the shared `abs_import_runs` table. The Audiobookshelf importer is scoped to `DefaultSourceID`.
- `WithRunGate` shares one `RunGate` between importers. They write the same authors, books and series, so only one may run at a time. The loser gets `ErrOtherImportRunning`, which also matches `ErrAlreadyRunning`.
- `NormalizedLibraryItem.ExtraEbookPaths` registers further ebook formats of the same book. Audiobookshelf items never set it.
- `WithItemProgress` records each imported item in `import_item_progress` with a hash of its inputs, so the next run passes over the items a stopped run already brought in while they are unchanged (#4264). A run that reaches the end clears the records. A dry run neither records nor clears, and `full: true` processes every item. The Audiobookshelf importer does not set it, because its enumerator keeps a checkpoint.

A source built this way must keep its library ids out of the Audiobookshelf id space (BookOrbit prefixes them with `bookorbit-`), because provenance and checkpoints are keyed by source id plus library id. It gets no checkpoint and no resume at startup: `ResumeInterrupted` only picks up runs that stored a checkpoint, which the built in enumerator alone does. `WithItemProgress` is what lets the next run started by hand continue where a stopped one left off.

A dry run counts a new author once however many of their books it sees, tracked per run in `ImportStats`.

## Contributor Notes

When changing the ABS importer:

- prefer extending the existing ABS importer and enumerator helpers instead of introducing a second runner shape
- keep ABS-created rows shared unless product requirements explicitly change
- preserve the metadata-first, filesystem-aware behavior
- update `tests/abscontract` when external contract assumptions change
- run `go test ./cmd/... ./internal/... ./tests/abscontract/...` and `make abs-contract` when touching importer behavior

If this feature grows beyond one configured source or needs richer persisted source state, revisit whether `abs.*` settings should become a dedicated source table. Until then, keep this document focused on the implemented path rather than speculative phase planning.
