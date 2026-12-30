# ABS Import

Bindery can import Audiobookshelf (ABS) catalog metadata into the main Bindery library so you do not have to recreate authors, books, series, and editions by hand.

This page is the user-facing companion to [`docs/abs_import.md`](./abs_import.md), which remains the implementation-focused reference for contributors.

## What It Does

The current ABS importer supports one configured ABS source and one or more selected target book libraries at a time. From that source, Bindery can:

- test API-key access and discover the ABS book libraries visible to that key
- import the ABS catalog metadata it can read for each visible item
- create or match shared authors, books, series, and editions in Bindery
- preserve ABS provenance so reruns stay idempotent
- import unmatched items directly and queue only genuinely ambiguous matches for manual review
- show recent runs, dry-run previews, rollback previews, and conflict resolution state

The importer is metadata-first and shared-filesystem-aware. If ABS reports file paths that Bindery can see under its configured library roots, Bindery records those files through the normal file ownership logic. If the paths are missing, outside scope, or mounted differently, the import can still succeed as metadata-only.

The importer also supports ABS-to-Bindery path remaps when the same files are mounted at different prefixes on each side. For example, ABS might report `/audiobookshelf/media/Author/Book` while Bindery sees the same files at `/books/media/Author/Book`. In that case you can add a path remap so Bindery rewrites the ABS prefix before validating and attaching files.

## What Gets Imported

Bindery does not just create a shell entry with a title. It imports the ABS metadata fields it can map into Bindery's model, including:

- authors
- books
- series and sequence numbers when ABS provides them
- ebook and audiobook editions (a combined item — epub stored alongside the audio files — imports both, even when the ABS library has "Audiobooks only" set and the epub is only listed as a supplementary file. A companion PDF, .txt, .rtf or comic archive beside the audio is treated as the audiobook's material, not an ebook edition, so it does not add an ebook to the book)
- description
- release date
- genres
- language
- narrator
- duration
- ASIN
- media type
- ABS provenance and import-run history

If an ABS field has no Bindery equivalent, it may not be stored. This importer is broad, but it is not a raw mirror of every ABS field.

A book's media type only ever widens: import an item that has both an epub and audio files and the book becomes dual-format for good. An item that exposes no files at all is left out of that decision, because ABS sometimes lists an item without its files and Bindery cannot tell "audiobook" from "not told yet". In 1.32.1 and earlier such an item was counted as an audiobook, which quietly made ebook-only books dual-format and sent them back to Wanted at the next import even though the ebook was there (#2169). Upgrading stops it happening again but does not repair rows already widened. To fix one, set its media type back to the format you actually want (`PUT /api/v1/book/{id}` with `{"mediaType":"ebook"}`, or the media-type control on the book) — Bindery re-derives the status from that and returns the book to Imported on its own. Setting the status alone does not hold, because the next time a file is registered the derivation runs again and demotes it.

## Import Quality Matters

Import quality depends heavily on ABS metadata quality.

The more books you already have in Audiobookshelf with complete, high-quality metadata, the better the import will go. In particular, stable identifiers like ASINs make matching much more reliable, reduce ambiguous title-only decisions, and shrink the manual review queue.

A good pre-import cleanup pass in ABS is worth it. If your library already has strong author metadata, consistent titles, linked series, and ASINs where available, Bindery can resolve more items automatically and with fewer conflicts.

## Before You Start

- Use an ABS API key for a user that can see the target book libraries. ABS admin access is not required. The key only needs permission to authenticate and read the libraries you plan to import.
- Pick the ABS book libraries you want to import from.
- If ABS and Bindery see the same storage under different mount prefixes, configure path remaps such as `/audiobookshelf:/books/audiobookshelf`.
- Path remaps are prefix rewrites. The left side is the path prefix ABS reports, and the right side is the path prefix Bindery can actually read. Bindery applies the rewrite before checking whether the resolved file lives under a Bindery-visible library root.
- If ABS runs on Windows, its paths carry a drive letter. Write the pair as `S:\Audiobooks:/mnt/Storage/Audiobooks`; the colon after the drive letter is part of the path and is not treated as a second separator. Either slash works on the Windows side and matching ignores case.
- If you want the best initial match rate, it helps to make sure your ABS library metadata is already in good shape before importing.

## Import Flow

1. Open `Settings -> Audiobookshelf` (admins only).
2. Save the ABS base URL, API key, label, target book libraries, and any optional path remaps. Saving stores normalized settings without contacting ABS. If you change the base URL and do not enter a new API key, the saved key is cleared so it is never sent to the new address.
   - The base URL needs a scheme, and it may carry a port. On a single host running everything under Compose that is usually `http://audiobookshelf:13378`. Typing `audiobookshelf:13378` without the scheme is rejected, because Go reads the port as the scheme.
3. Test the connection and list available book libraries.
4. Pick one or more book libraries from the list, or keep known saved library IDs until listing succeeds.
5. Start a dry run if you want a safe first pass.
6. Start the import.
7. Review any queued items or metadata conflicts.
8. Use rollback preview or rollback if you need to undo a run. A book the run created is kept, with its files, when Bindery imported a file for it after the run finished; the preview and the result say so. Remove such a book from the library yourself if you want it gone.

## Review Queue And Conflicts

Bindery distinguishes between an item it could not match locally and an item it matched *ambiguously*.

- **Unmatched** authors and books — where Bindery's local matcher finds nothing close — are **not** sent to review. They are created/imported directly, and a confidence-gated upstream lookup still relinks the new row to the metadata provider when it finds a confident match. This is deliberate: an unmatched author is not an uncertain one, and parking every unmatched item in review previously sent the bulk of a folder-backed ABS library to the queue even for well-known authors.
- **Ambiguous** matches — a close-but-uncertain local candidate — are the only items sent to the review queue, so you can confirm or correct the author or book match yourself.
- **A file already tracked on another book** — when the file an item reports is already on a Bindery book under a different spelling of the author, the item is queued as an ambiguous book match instead of creating a duplicate book that could never take the file. Resolve it to the book or its author in review; approving it imports the book.
- When ABS metadata and upstream metadata disagree for mapped fields, Bindery keeps the current applied value temporarily and records a conflict so you can choose the winning source.
- Placeholder ABS authors can be relinked during conflict review when Bindery can confidently connect them to upstream metadata.
- **An author you pick in review is remembered.** When you resolve an item onto an author with a different name, such as `Richard Bachman` onto `Stephen King`, Bindery stores that name as an alias of the author, and later imports follow it. Picking another author for the same name later replaces the earlier pick. If another author already holds the name as an alias that Bindery relies on, the item still imports to the author you picked, but the name is not remembered: the review page tells you which author holds it, and removing the alias on that author's page before you import lets your pick be stored. Picks made before Bindery remembered them this way are restored on upgrade when the review queue still has them.

## Known Behavior

- Only one ABS source is supported in the current MVP.
- Selected ABS book libraries are imported sequentially. Each selected library creates its own import run, rollback scope, and summary.
- If one selected library fails, later libraries are not started and earlier completed library runs are preserved.
- Saving settings does not test the ABS server. Use **Test connection** or **List libraries** when you want live validation.
- The library selector shows book libraries only, and imports reject non-book library or item responses before scanning.
- Imports are asynchronous.
- Non-visible file paths become metadata-only imports instead of hard failures.
- Each item has 10 minutes. An item that runs past that is marked failed with a timeout message, logged at WARN, and skipped so the rest of the import continues; a restart resumes after it, and importing again retries it.
- Failed items are recorded on the import run with their message, so the run itself lists what failed instead of only the last 100 status results.
- Ambiguous title matches are not auto-applied.
- A book whose ISBN only a fallback provider matched is not relinked while your primary metadata provider is not answering. The row keeps the identity it already had, the summary says `book relink skipped` and names the provider that failed, and the next import retries. A primary that answers without the ISBN still lets the fallback's record through.

## Big Libraries

With enhanced Hardcover on, each item gets a Hardcover series match, and that is what makes a big library slow. Bindery remembers how the match went for each item:

- **Matched** items are not searched again until the item changes (its title, author, series names or linked book).
- **No result**, or several Hardcover series too close to pick from, is retried after about a month: 30 days plus up to 7 more, spread per item so a big first import does not all fall due on one night.
- **Failed calls record nothing.** An item whose Hardcover call failed, from rate limiting, an outage or a spent quota, is retried on the next run.

So the first import is the expensive one. A large one can use up the Hardcover daily quota. When Hardcover is your primary metadata provider, the import stops once Hardcover reports the quota spent: that library's run shows as failed with the time the quota resets, later libraries are not started, and the next import picks up from where it stopped. Either way, a big first import can take a few runs before series matching is done.

There is no "changed since" cursor. Every run walks all the configured libraries, but once items are matched the walk is mostly reading ABS and skips their Hardcover series searches, so later runs make few Hardcover calls.

A re-run also does not look up an author or book that is already linked to your primary metadata provider. For such a book the item only fills an empty description, release date or language (a conflict you settled for the ABS side still takes the ABS value), so the provider's values stay and no new conflicts are raised for it.

Two options on `POST /api/v1/abs/import` help here. They are API only for now; the Settings button sends neither.

- `"libraryIds": [..]` imports just those libraries. Each must be one you configured.
- `"full": true` ignores what was recorded and what is already linked, and re-checks every item. Skipped items also skip the upstream metadata re-merge and the linking of volumes Hardcover later adds to their series, and a dry run leaves out the Hardcover part for them, so use `full` when you want those refreshed.

**Duplicate series.** If you imported both Calibre and Audiobookshelf, the same series can exist twice in your library. Bindery then cannot tell which one to link, records the item as ambiguous, and counts it as `seriesLinkFailed` in the run summary (`GET /api/v1/abs/import/runs`). Merge the duplicates on the Series page ([Finding Duplicate Series](./Hardcover-Series-Wiki.md#finding-duplicate-series)). Merging two series with the same title makes the ambiguous items due again, so the next normal import retries and links them; you don't need `"full": true` for that. Ambiguous items nobody merges wait for the same monthly retry as a miss. The Calibre import used to make those copies whenever it ran after this one; it now files its books into the series that is already there, so new ones stop appearing, but copies an earlier import made stay until you merge them.

## Troubleshooting

- Connection test or library listing fails: verify the saved ABS base URL, API key, and that the key can see the target book libraries.
- Import rejects a selected library: use **List libraries** and choose book libraries. Podcast or other non-book ABS libraries are not imported.
- Files are not attaching after import: look for `abs import: item files not attached, imported metadata only` in the log. It names the reason, the roots Bindery accepts, and your `abs.path_remap`. A remap only translates paths; the remapped path must still resolve under a Bindery-visible library root (`BINDERY_LIBRARY_DIR`, `BINDERY_AUDIOBOOK_DIR`, or a root folder).
- Repeat imports are slow on a big library, or the first import stops partway: see [Big Libraries](#big-libraries).
- Too many review items: improve ABS metadata quality first, especially ASIN coverage and author/title consistency, then rerun.
- Unexpected metadata disagreements: resolve them from the conflicts panel instead of rerunning until the same field flips back and forth.

## See Also

- [`docs/abs_import.md`](./abs_import.md)
- [`docs/DEPLOYMENT.md`](./DEPLOYMENT.md)
