# Multi-User

Several people can sign in to one Bindery with their own credentials. Authors, books, downloads, history, requests, recommendations and import lists can be owned by an account. Quality and metadata profiles are shared across the instance and managed by admins.

## The supported model

One install, run by an administrator, with accounts for the people it is shared with. There are two ways to run it:

- **One shared library** (the default). Accounts differ by role only. Every `admin` and `user` sees the same library.
- **A library per account** (`BINDERY_ENFORCE_TENANCY=true`). A `user` sees and changes their own library records, can see but not change shared ones (no owner), and admins see everything.

Neither is the same as separate instances. There is one database, one library tree on disk, one set of indexers, download clients, profiles and settings, and one copy of each book. People who need any of those to be their own should run their own Bindery. [What is shared and what is per account](#what-is-shared-and-what-is-per-account) has the detail.

With tenancy on, some 409 responses confirm that another account holds a work or release ([GHSA-5vf9-gfvx-h828](https://github.com/vavallee/bindery/security/advisories/GHSA-5vf9-gfvx-h828)).

> **Root folders are not per-user.** They are a single shared, admin-managed pool (Settings → Root Folders), and import destinations resolve per-author plus a global default. There is no per-user library directory. Every `admin` and `user` can list the root folders and pick any of them for an author. Only admins add or remove them. Per-user root folders are not planned ([#1220](https://github.com/vavallee/bindery/issues/1220) was closed without being built).

> **Important — data isolation is opt-in.** Per-user data isolation is gated behind the `BINDERY_ENFORCE_TENANCY` environment variable, which **defaults OFF**. With it unset (the default), any authenticated user can see and manage *all* data — Bindery behaves like a single-user instance regardless of how many accounts exist. To make users see only their own library, set `BINDERY_ENFORCE_TENANCY=true`. With it off, a `user` account can also delete another account's books together with their files on disk (`DELETE /api/v1/book/{id}?deleteFiles=true`); the startup warning says so.
>
> When enforcement is on, Bindery scopes:
> - **Tier-2 join-scoped resources** — download queue, history, pending grabs, and the OPDS catalogue — to the requesting user.
> - **History** by the account each entry belongs to. An entry belongs to the owner of its book, or when the book has no owner, to the owner of the download or the person who made the change. It keeps that owner after the book is deleted, so a deleted book's grabs and imports stay in its owner's history and nobody else's. An entry with no owner is shown to a user who is not an admin only while its book exists and is one they can see; an entry with neither an owner nor a book (such as history recorded before this rule for a book since deleted) is shown to admins only. Only the entry's owner or an admin can delete it or blocklist its release, and only an admin can for an entry with no owner. Deleting a user removes their history with a purge and hands it to the new owner with a reassign.
> - **Refresh all authors.** For a user who is not an admin, Refresh all refreshes only the authors they own and leaves shared (unowned) authors to an admin. Its progress is that user's own run: counts cover their authors only, and they never see another account's run. An admin's Refresh all still covers every author.
> - **Discover recommendations.** For a user who is not an admin, recommendations are built from their own books and authors plus shared ones, and only ever suggest a book they could already see. The Hardcover want to read list behind the instance's Hardcover token feeds an admin's recommendations only.
> - **Per-user resources** — each user's own authors, books, and password. (Root folders are **not** per-user; see the note above. Quality and metadata profiles are not per user either: every user and admin sees the same profiles, and only admins create, edit or delete them. The API key and the notification webhooks are instance wide and admin only.)
> - **Background Hardcover list syncs** to the list's owner: a list decides whether to create a book by reading only the rows its owner can see, so one user's list never skips, widens or re-opens another user's book and never reuses another user's author. Rows with no owner stay shared and reusable by every list. Because a book's Hardcover id is unique across the whole instance, a work another user already holds cannot be created a second time; the sync leaves that row untouched, logs whose it is, and counts the book as skipped. An author another user holds is no reason to skip: the list owner gets their own row for that author.
> - **Adding books and authors** by hand, from a recommendation, or through an author's catalogue sync. For the same reason a work another user already holds cannot be added again: Add Book answers 409 "book is held by another user" before it creates or fetches anything, and the answer says nothing else about that row. Matching an added book against a title already under a shared (unowned) author only considers rows the caller owns, plus, for an admin, rows that have no owner, so an add never adopts or changes a row another user owns, and a user who is not an admin never adopts a shared one either: they get a row of their own. Every way of adding a book by hand (Add Book, a manual book, a recommendation) gives it the same owner: the owner of the author it is filed under. A book a user who is not an admin adds under a shared author belongs to them, not to everyone; an admin's stays unowned. So an admin who adds a book under an author they own gets a book in their own library, and one added under another account's author goes to that account's library, whichever of the three ways the admin used. A recommendation that names its author only by name, where several accounts each hold an author with that name, is filed under the shared one if there is one, and otherwise is left unowned rather than put in one of those accounts' libraries. For a user who is not an admin, an author alias only matches an author they can see, and a recommendation is only filed under their own or a shared author and belongs to them; an admin, who sees every library, still matches any. A catalogue sync only re-links a book whose owner matches the author it is syncing, so it never moves a book between a user's library and a shared author or another user's.
>
> **Shared rows are read only for users.** A row with no owner (an author or book an admin added, one an ABS, Calibre, Readarr or Goodreads import created, or one from before per user ownership) is shared: with enforcement on, every user can see it, but only an admin can change it. A `user` who tries to edit, delete, merge, refresh or re-link a shared author, or edit, delete, rebind, exclude or replace the cover or file of a shared book, gets the same 404 as for another user's row, from the single item routes and the bulk actions alike, the search action of the book and wanted bulk endpoints included: a `user` who asks to search a shared book gets "not found" for that id, so no search or download is queued for a book they could not edit. The same holds for automatic downloads and pending releases for a shared book: they are not in a user's queue or pending list, and a user cannot delete, retry or grab them by id. Adding a book under a shared author still works, because it writes the new book, which belongs to the user, not the author. The add paths do not change shared rows for a user either: adding an author whose name matches a shared author answers 409 naming that author instead of re-linking it to the provider, adding a book does not adopt a shared book with the same title (the user gets a book of their own), and removing their own download with "unmonitor book" leaves a shared book monitored. One shared update does still happen on a user's add: a shared placeholder author created from a DNB record with only a name is linked to the provider's author id when someone adds a book by that author, so every user keeps adding under the one author. Another account's own placeholder is never touched. That link replaces only its id, name and description, never its owner, monitoring, profiles or root folders. A user also cannot delete one of their own authors, or merge it into another, while a book under it belongs to someone else or to nobody: both would take that book with it, so the request answers 409 and an admin has to do it.
>
> **A shared author's other rows stay private.** An author can hold books from several accounts' libraries, so with enforcement on a `user` only ever reaches their own books plus unowned ones through that author, never another account's. That covers the books list with `includeExcluded=true`, the author's duplicate review and the library wide duplicate review (a group with fewer than two of the caller's own books is not listed), and the author's series list (a series linked only through someone else's books is left out). The author level actions that rewrite every book under an author (editing monitor settings with "apply to existing books", the genres action, and the bulk set media type, monitor, set monitor mode and search actions) change or search only the books the caller may write, skip the rest without an error, and never touch another account's or a shared book. Admins, API key requests and installs with enforcement off are unchanged and still reach every book.

> **Series follow the books.** A series is stored once (one row per foreign id, however many accounts' books link to it), but with enforcement on a `user` sees it only while it links at least one book they can see, meaning their own or an unowned one. That holds for the series list and its total, a series by id, and its Hardcover link and diff. A series linked only to other accounts' books, or to no books at all, is not listed and answers 404 by id, the same as a series that does not exist; only an admin sees a series with no books. A series linked to books from several accounts shows each account only its own books and the unowned ones. Series changes are admin only. Admins, API key requests and installs with enforcement off see every series, as before.

> **Each account holds its own author; a book is held once.** With `BINDERY_ENFORCE_TENANCY` on, two accounts can follow the same author: when alice has Frank Herbert and bob adds him, or adds a Herbert book nobody holds, bob gets his own Frank Herbert with his own monitoring, profiles and root folders, and each account sees only its own (plus shared ones with no owner). An author is unique per owner and provider id (`authors` and `author_identifiers`, since migration 130; a shared author counts as one owner). An account that can already see the author, its own or a shared one, still gets 409 "author already exists" naming that author. Admins see every library, so an admin adding an author another account holds gets that 409 too, as before. Books are still unique across the whole instance (`books.foreign_id`, `book_identifiers.foreign_id`): adding a book another account already holds answers 409 "book is held by another user", as above, and an author's catalogue sync skips the works another account holds, so bob's Herbert lists only the Herbert books nobody else has. Each account's copy of an author is refreshed on its own, so a popular author is fetched once per account that follows it. Alias names are unique per owner (`author_aliases`, since migration 151; a shared author counts as one owner), so an alternate spelling recorded for alice's Herbert is recorded again for bob's, and within one account a name still points at one author. Deleting an account whose library is reassigned, or purged while another account's books sit under its authors, folds an author into the receiving account's own row for the same author when it has one: a row sharing any provider id with it, its main one or an alternate, preferring the row with the same main id. The folded author's name is kept as an alias on the kept row (and logged with both ids), so a wrong provider mapping can be undone by hand. Within one account no provider id ever answers to two authors, and a merge or an account deletion drops an id rather than break that.
>
> With enforcement off nothing changes: the library is shared, an author has one row whoever added it, and a second account adding it gets the same 409 as before. Turning enforcement off after accounts have added their own copies keeps those copies, and with the library shared every account then sees each of them, so the author is listed once per account that held it. Each copy can still be edited, monitored and refreshed. A new add or import of that author lands on the oldest copy. A catalogue sync of one copy never moves a book filed under another account's copy (two rows of different accounts that share any provider id count as copies, even when their main ids differ), so each book stays with the copy it was added to. Changing a copy's main id to one that another copy already holds is refused. To get back to one row, merge the copies (open the one to keep and use **Merge…**); a provider id another author of the kept copy's account already holds is dropped from the merged copy rather than given to two authors.

> **Admins see everything in list views.** With enforcement on, an `admin` is never filtered by ownership: the authors and books list endpoints (and the OPDS feed) return *all* users' libraries plus unowned/global rows, the same way an admin can already open any single item by ID. This is a **shared library across admins**, by design: it does not widen access, it makes lists consistent with per-item access. Non-admin (`user`) accounts stay isolated to their own rows plus unowned/global rows. Requests authenticated by API key, and requests the auth mode admits without a login (every request in `disabled` mode, local clients in `local-only` mode), act as the administrator: they carry the admin role and the first admin account's id, so they are likewise unscoped and anything they create is owned by that admin. The one exception is a request made with `forUser` (see **Requests made for another account** under [Requester](#requester)), which is owned by the account it names.
>
> Role-based gating of admin-only configuration (indexers, download clients, user management, system settings) applies in **both** modes — that does not depend on `BINDERY_ENFORCE_TENANCY`. The flag only controls whether *library data* is partitioned per user.
>
> Bindery logs a warning at startup when it sees more than one account with the flag off, so the combination is at least visible to whoever added the second user. Sharing one library between accounts is a supported setup; the warning exists because nothing else says which one you are running.

> **Choosing an auth mode: `local-only` requires `BINDERY_TRUSTED_PROXY` behind a proxy.** In `local-only` mode any client whose resolved IP is private is served with admin rights and no login. Bindery resolves that IP from the TCP peer unless `BINDERY_TRUSTED_PROXY` names the proxies whose `X-Forwarded-For` it may trust, so behind a reverse proxy or a Kubernetes ingress the peer is the proxy's own private address and every proxied request qualifies. Set `BINDERY_TRUSTED_PROXY` to your proxy's IP or CIDR, or pick `enabled` (or `proxy`) mode. Bindery logs a warning at startup and on a mode change when it sees this combination. An instance reached directly on a LAN with no proxy in front is unaffected.

> **The Calibre delivery queue is install wide.** There is one Calibre target per install, so the queue under `/api/v1/calibre/deliveries` is admin only and not scoped by owner: it holds every user's ebooks. The same goes for the Calibre bridge pull routes under `/bridge/v1`: whoever holds the Calibre plugin key can list and download every queued book, whichever account imported it. Treat that key like an admin credential. See [API.md](API.md#calibre-bridge-pull).

A library upgraded from an install that never had a user account (including any database from v0.5.2 or older) has no owner, so it is shared: every account sees it, accounts added later too, and with tenancy on only an admin can change it. Creating the first admin does not take ownership of it.

For upgrade instructions and migration steps, see [docs/upgrade-v1.md](upgrade-v1.md).

## What is shared and what is per account

This section describes an install with `BINDERY_ENFORCE_TENANCY` on. With it off, `admin` and `user` accounts share the library records in the first table. Requests and recommendations stay per account in both modes, and whatever the [capability matrix](#capability-matrix) reserves for admins stays admin only. The `requester` role is described under [Requester](#requester).

### Library records

| Records | What a `user` sees | Notes |
|---------|--------------------|-------|
| Authors, books and their files | Own and shared | Shared rows are read only |
| Series | Series linking at least one book they can see | Stored once for the instance. Changes are admin only |
| Downloads, queue, pending grabs | Own | |
| History | Own, plus ownerless entries for books they can see | The full rule is in the History bullet above |
| Wanted list, library search, library export, language counts, duplicate review, OPDS | Built from the books and authors they can see | |
| Requests | Own | Admins see and decide all of them |
| Recommendations, dismissals, excluded authors | Own | |
| Import lists | None | Admin only. A list syncs into the library of the account in its `ownerUserId`, or into the shared library when it has none |
| Blocklist | None | The list is admin only. A `user` can add to it from their own History. Scope is described under [Grabbing as a user](#grabbing-as-a-user) |

### Shared by design

Admins manage these for the whole instance. There is no per account copy.

- **Profiles and naming:** quality profiles, metadata profiles, delay profiles, naming templates, root folders and the default root folders.
- **Settings:** auto grab, default media type and monitoring, search, refresh, scan and sync schedules, metadata providers and their tokens, and the rest of Settings. Changing one changes it for everybody.
- **Sources:** indexers, Prowlarr and download clients, including their categories, query limits and provider quotas. Every account's grabs go through the same clients, so whoever can open a client's own interface sees all of them.
- **Outputs:** notification webhooks (they carry events for every account's books), and the Calibre, Grimmory, Audiobookshelf and BookOrbit integrations.
- **Operations:** logs, backups (the whole database), library scan, unmatched files and adoption, manual import, reorganize and the database check.
- **Credentials:** the API key acts as the administrator, and the Calibre plugin key covers every queued book.
- **Metrics:** `/metrics` needs no login and reports instance wide figures (see [metrics.md](metrics.md)).

### What only exists once

When two accounts want the same thing, these are the rules.

| Thing | Unique across | What happens for the second account |
|-------|---------------|-------------------------------------|
| Author | Owner and provider id | It gets its own copy. If the author is shared, or the second account is an admin, the add answers 409 "author already exists" |
| Author alias name | Instance | The spelling is not recorded a second time. A merge lists it under `AliasesSkipped` |
| Book, edition | Instance | The work cannot be added again (409 "book is held by another user"), and a catalogue sync skips it |
| Series | Instance (provider id) | It uses the same series and sees its own and shared books in it |
| Download | Instance (release GUID) | A `user`'s grab is refused. An admin can grab over a stale entry. See [Grabbing as a user](#grabbing-as-a-user) |
| Pending release | Release and book | It gets its own entry |
| Request | Account, kind and provider id | It gets its own request |
| Book file | Path | The import takes a numbered name such as `Name (2).epub`, or is blocked. See [Downloads, queue messages and shared folders](#downloads-queue-messages-and-shared-folders) |
| Quality profile name, root folder path, setting | Instance | One admin managed value for everyone |

For a format missing from a book a `user` cannot change, they file a request and an admin decides (see **Tenancy** under [Requester](#requester)).

### Files on disk

All accounts write into the same library tree. The layout comes from the naming templates and the author's root folder, not from the account, so two accounts' copies of an author can share a folder. Anyone with access to the volume, or to a server that reads it, sees every account's files.

### Background jobs

Jobs run once for the instance, on the instance's schedules. None of them signs in as a user.

| Job | Works over | Owner of what it creates |
|-----|------------|--------------------------|
| Wanted and upgrade search | Every account's books | A download takes the book's owner |
| Download check, stall check, download trim | Every download | Existing rows keep their owner |
| Metadata refresh, author discovery | Eligible authors, each account's copy separately | A new book takes the author's owner |
| Series monitoring | Monitored series, except one with no recorded account that holds several accounts' books, which is left alone | A new book takes its author's owner, so one under a shared author is shared. An author the check creates belongs to the account that turned monitoring on, or, with none recorded, the one account whose books are in the series |
| Hardcover list sync | Every enabled list | The list's owner |
| Recommendations | Each account in turn | That account |
| Library scan | The whole library | Matches files to existing books |
| Calibre library import | The one Calibre library | A book takes the author's owner. An author the import creates is shared |
| Calibre delivery, download client health, file sizes, log trim, telemetry | The instance | Nothing owned |

The 2026-10 review of multi user separation, what it fixed and how it was rechecked, is recorded in [audits/2026-10-multi-user.md](audits/2026-10-multi-user.md).

## Role model

Three roles exist: `admin`, `user` and `requester`.

- The **first account** created through the `/setup` wizard is always `admin`.
- Users created by an admin via the **Users** page (the people icon in the header) default to the `user` role.
- OIDC auto-provisioned users get the `user` role by default, or whatever `BINDERY_OIDC_DEFAULT_ROLE` says (`requester` is supported). To make the IdP authoritative for the admin role, set `BINDERY_OIDC_ADMIN_GROUP` so users in that IdP group are promoted automatically; see [OIDC role mapping](auth-oidc.md#oidc-role-mapping) in [docs/auth-oidc.md](auth-oidc.md).
- Proxy auth provisions `user`. There is no header to role mapping; an admin sets the role after the account exists (see [docs/auth-proxy.md](auth-proxy.md#roles)).
- An admin can change any user's role at any time: the role select on the Users page, or `PUT /api/v1/auth/users/{id}/role` with `{"role": "admin"}`, `{"role": "user"}` or `{"role": "requester"}`. The last admin cannot be demoted to either other role.

### Capability matrix

| Action | `admin` | `user` | `requester` |
|--------|:-------:|:------:|:-----------:|
| View and manage own authors/books/downloads | Yes | Yes | No |
| View shared authors/books (no owner) | Yes | Yes | Titles only, read only |
| Change or delete shared authors/books (no owner) | Yes | No, with tenancy on | No |
| View quality/metadata profiles (shared across the instance) | Yes | Yes | No |
| Create, edit, delete quality/metadata profiles | Yes | No | No |
| View or remove blocklist entries | Yes | No | No |
| Blocklist a release from own history | Yes | Yes | No |
| Manage root folders (single shared/global pool) | Yes | No | No |
| Change own password | Yes | Yes | Yes |
| Read or rotate the instance API key | Yes | No | No |
| Configure notification webhooks | Yes | No | No |
| View other users' library data | Yes | No | Titles only, read only (see [Requester](#requester)) |
| Manage other users' library data | Yes | No | No |
| Search metadata providers | Yes | Yes | Yes, rate limited |
| Grab a release from indexer search results | Yes | Yes | No |
| Grab a download URL no search returned (API) | Yes | No | No |
| Ask for a book or an author | Yes | Yes | Yes |
| Approve or decline requests | Yes | No | No |
| Download book files, use OPDS | Yes | Yes | No |
| Create, edit, delete users | Yes | No | No |
| Change user roles | Yes | No | No |
| Configure indexers | Yes | No | No |
| Configure download clients | Yes | No | No |
| Configure system-wide settings | Yes | No | No |
| View admin settings tabs in UI | Yes | No | No |
| Trigger a backup or a migration import | Yes | No | No |
| Start a library scan | Yes | No | No |
| See server path configuration (storage health, path settings, last library scan) | Yes | No | No |
| See root folder paths, and the file paths of books they can see | Yes | Yes | No |
| Change series, import lists or delay profiles; manual import, reorganize, adopt unmatched files | Yes | No | No |
| Read stored settings (`GET /api/v1/setting`) | Yes, all but secrets | Only the few a user screen reads (see below) | No |

### Grabbing as a user

A `user` account grabs releases from the search results Bindery showed it. `POST /api/v1/queue/grab` looks the release up by its `guid` among recent search results and sends the download URL the server recorded for it, credentials included, whatever `nzbUrl` the request carries. That applies to every caller: an admin grabbing a recent search result also gets the recorded URL. A release no recent search returned, or one whose results have aged out (24 hours, or a restart), is refused for a user account with a message to run the search again. Admins, API key requests and requests the auth mode admits as the admin fall back to the `nzbUrl` they posted.

With `BINDERY_ENFORCE_TENANCY` on, a grab's `bookId` must be a book the caller may change, the same check the book routes make: a book that belongs to another user, or a shared book with no owner, answers 404 for a `user` account (for a shared book the message says only an admin can grab for it), and the grab creates no download or history row. Bulk search from the book and wanted pages holds to the same write check. Admins are unchanged. A release whose queue row is not the caller's to change answers 409 without describing that row, whatever its state or age. That covers another user's row and a shared one with no owner, so a `user` account never takes over a failed, `importBlocked` or imported row it does not own; the download keeps its owner, book and queue entry. The release GUID is unique across the instance, so the grab cannot make a second row beside it; an admin clears a stale row, or grabs over it, since an admin keeps reusing any row. A `user` still re-grabs a dead row of their own. The scheduler's automatic re-grab is unchanged and still claims a row that has been dead for six hours.

A release grabbed without a `bookId` (the Search page does not tie a release to a book) is matched to a book when it finishes, from the file's embedded metadata, its file name and the release title. With `BINDERY_ENFORCE_TENANCY` on and a `user` account owning the download, that match only considers the user's own books and books with no owner. If none of those matches, the download stays unmatched in the queue. A download owned by an admin, or with no owner, is matched against the whole library, as is every download with tenancy off.

A blocklist entry filed for one book blocks that release for that book only, so a release blocklisted for one user's book (a grab or import blocklisted from its History, or a format or language its profile refused at import) does not stop another user's book from grabbing it. A release the download client failed as broken or reported stalled stays blocked for every book, since it is broken for everyone, and so does a failed or stalled download any user blocklists from their own History, as before. Blocklisting from your own History says "already blocklisted" only when an entry already blocks what yours would, so it does not reveal another user's entry for their own book.

### Downloads, queue messages and shared folders

An audiobook stored as a folder downloads as a zip, from the web app and over OPDS. The zip holds the folder's files except any file or subfolder another book tracks, matched without regard to ASCII case (letters outside ASCII must match exactly). Untracked files in the folder, such as cover art, cue sheets and nfo files, are included. This applies in both tenancy modes.

Download client errors are admin detail, like the rest of the download client configuration. In `GET /api/v1/queue`, a `staleClients` entry gives a non admin the client's name and the message `download client unreachable`, and a row whose release the client refused or could not be reached for shows a non admin `failed to send the release to the download client` as its `errorMessage`. Admins get the client's own error in both places. A `downloadFailed` History entry and the failure notification for such a grab carry that short message, with a hint about the kind of network failure, for every account; the client's own error is in the log. Older History entries that hold a client error show the short message to non admins. This is decided by role, so it applies in both tenancy modes.

With `BINDERY_ENFORCE_TENANCY` on, an import whose destination path is already tracked by a book owned by someone other than the download's owner is blocked with a message that another book in the library uses the path, without naming that book. When the same account owns both, or tenancy is off, the message names the book and points at Fix match.

## Requester

A requester asks for books; an admin decides. It is the role for people who share an instance but should not grab, delete or configure anything: family, friends, a book club.

**What a requester can do**

- Browse the library read only. The Library page lists each book's title, author, series, cover, status and which formats are on disk. It comes from `GET /api/v1/requests/library`, a projection built field by field, so it carries no file paths, owner ids, provider ids or links into book pages.
- Search the metadata providers from the Request page, the same search the Add dialog runs. Those searches spend provider quota, so each requester is limited to a burst of 20 and then one every 3 seconds; creating a request looks the item up too and spends the same allowance. Cover images have a separate, larger allowance.
- Request a book or an author, choosing only the format and, for a book, optionally a language. Bindery looks the item up itself and stores the title and author the provider reports; nothing else the requester sends is kept. A request for something already in the library, or already requested by the same person, is refused with a sentence saying so.
- Follow their own requests on My requests: waiting, approved, available once a file is imported (for an author, how many of the author's books are in), or declined with the admin's reason. A pending request can be withdrawn.
- Ask for a book to be removed from the library, with **Ask to remove** under the book on the Library page. That is a request like any other: it waits for an admin unless the admin has turned on self service removal (see **Removal requests** below).
- Change their own password, and sign in and out.

**What a requester cannot do**

- Add, grab, search indexers, delete, edit or refresh anything (a removal request is the only way a requester's action can lead to a delete, and it never reaches the delete routes), or see the queue, history, blocklist, wanted list, calendar, series or recommendations.
- Open book or author pages, download a file, or use OPDS (OPDS answers 403 for a requester whether they sign in with a cookie or with Basic credentials).
- See settings, profiles, root folders, indexers, download clients, notifications, users or system pages, or read the API key.
- Have more than 25 requests waiting at once. An admin can change that with the `requests.max_pending_per_user` setting.

These limits are enforced on the server, not just hidden in the UI. Every API route a requester may call is on one allow list (`auth.RequesterAllowList`); any other route, including one added in a later release, answers 403. The list is checked against the path after `BINDERY_URL_BASE` is removed, and a path that is encoded, doubled or dotted in a way that could route differently is refused rather than interpreted.

**Approving a request.** Admins see **Requests** in the nav with a count of pending requests. Approve opens the same choices as adding by hand (metadata profile, root folder, monitoring and format for an author; format and search on add for a book), prefilled from the instance defaults. Bindery then runs the ordinary add with the requester as the owner, so the new author and books belong to the requester. A book request whose author is new creates that author unmonitored, so only the search at approval runs; turn on [Monitor authors added with a book](User-Guide-Wiki.md#authors-added-with-a-book) to have the scheduled searches keep looking for it. Two admins approving the same request at once produce one add; the second is told it was already decided. Decline takes an optional reason, which the requester sees.

**Removal requests.** A requester can ask for a book that is in the library to be removed (#4472). The request names one book, the one the requester clicked, and shows in the queue with a red **Removal** badge. Approving it removes that book, and only that book: the author, the series and the author's other books stay. The approve form has one choice, **Also delete the book's files from disk**, which is off unless you tick it, so by default the library record goes and the files stay where they are. Decline works as for any request, with an optional reason. If other people asked for the same book (a request for it that was not declined, or an approved request for its author), the row says **Also requested by** and lists them, so you can see who else it would be taken from. With `BINDERY_ENFORCE_TENANCY` on, a requester can only ask about a book they can see, which is their own books and shared ones; any other id answers as if the book did not exist. Removal requests count toward the same pending cap as add requests, and the **Request** webhook fires for them with the title "Book Removal Requested".

Two settings in Settings, Advanced decide whether a requester ever removes a book without you. Both are off after an upgrade, and both are admin only to read and write.

| Setting | What it does |
|---------|--------------|
| `requests.removal_self_service` | **Requesters can remove books they requested without approval.** A removal request is approved at once when the book came into the library through that person's own approved request and nobody else asked for it. Every other removal request still waits in the queue. |
| `requests.removal_self_service_delete_files` | A removal that approved itself also deletes the files. Off, only the library record is removed. It does nothing unless the first setting is on, and it does not change what an admin's approval does. |

"A book they requested" means one thing: approving that person's book request is what put the book in the library. Bindery records this on the request when it is approved. These do not count, and the removal waits for an admin:

- A request that only added a format to a book that was already in the library, for example the audiobook of a book you had added as an ebook.
- A request that was approved after someone had already added the book, so the approval added nothing.
- A book that was deleted and added again. The earlier request was for the earlier copy.
- A request for the book's author rather than for the book.
- Any request approved before the upgrade that introduced removal requests, because nothing recorded how the book arrived.

What self service will never do: remove a book the account's own request did not bring in, remove a book another account also asked for, remove an author or a series, or remove more than the daily allowance (`requests.max_pending_per_user` removals and auto approved adds together per account per UTC day; the rest wait for an admin). The allowance counts every automatic approval once, so asking for a book, removing it and asking again uses it up like any other three requests. With tenancy on, self service also follows the rule the book routes apply, so a shared book or another account's book waits for an admin. The requester is told only whether the book was removed or the request is waiting, not which rule decided.

Two things an approver may see. If the book was matched to a different record after the request was made (Fix Match, a rebind), approving is refused with a sentence saying the book is still in the library; decline the request and the requester can ask again for the book as it is now. The line above the list says what really happened to the files: they were left on disk, the book had none on disk, they were deleted, or how many could not be deleted and are still on disk (a path outside the library folders, or one another book still uses), with the reason for each in the log.

A removal is a plain delete, the same one **Delete** on the book page runs. It leaves no marker that the book was removed on purpose. If the book's author is monitored for new books, a later refresh of that author can add the book back as a wanted book, as it can after any delete. To keep a book out for good, use **Exclude** on the book instead of removing it, or change what the author monitors.

**Asking for a language.** A requester can pick a language for a book; **Default** asks for none. The Requests page shows it, and the approve form lets the admin change it or set it back to Default. Approving puts the language on the new book and locks it before any search runs. A lock adds that language to the ones the author's metadata profile allows, for that one book: it does not turn other allowed languages off, and with a profile that allows any language it changes nothing about which releases pass. The book's title stays the one the metadata provider reports. Approving never changes the language of a book already in the library, since another user may rely on it. That includes a book the add would match by title. A book with no language is approved as it is and stays without one. If the book has a different language from the request's, the approval is refused with a sentence saying so, and an account that auto approves leaves the request in the queue. Set the language to Default to approve without it, or edit the book's language first. A book the library already holds in the requested format cannot be requested again in another language.

**When the book is already in the library.** A request can wait while someone else adds the same book. Declining always works. Approving no longer dead ends in "already in the library" (#3835). If the request asked for a format the existing book neither has on disk nor monitors (an ebook is there and the request wants the audiobook, or the book was unmonitored or skipped), approving monitors the missing format on that book, keeps the files it has, and searches if you left search on add ticked. Approving a request for a format on a book its owner skipped un-skips that format: the book becomes monitored and wanted again for what was asked, and the format it was skipped for is not added unless it was asked for too. If every requested format is already on disk or monitored, approving adds nothing and just resolves the request, and a line above the list says so. The one exception is search on add (#3961): when it is ticked and a requested format is monitored but has no file yet, approving also starts a search for it, whether or not the author is monitored. A format already on disk is never searched again. Either way the request ends up approved, pointing at the existing book, and shows as available to the requester once the book has its files. A request for no particular format means the instance's default format here, the same as everywhere else. In the queue, a pending book request whose formats the library already covers carries an **Already in the library** badge. Tenancy adds one rule: with `BINDERY_ENFORCE_TENANCY` on, an approval only changes a book the approving account may change, the same rule the book routes apply. An admin approving by hand may change any book, so a missing format is added to a book that belongs to a different account (the admin's, say) or is shared, and the book keeps its owner (#4089). This reverses the earlier rule (#3835) that an approval never changed another account's book. A requester's auto approval acts as the requester, so it never adds a format to, or searches for, a book that is not theirs; such a request waits for an admin instead (see **Tenancy** below). If the book already has or monitors every format the request asked for, approving resolves the request without changing it, whoever owns it, and the queue shows the **Already in the library** badge. Only the admin who approves sees the line saying what happened; the requester does not. Author requests are unchanged: approving a request for an author who is already in the library still answers 409, and the request can be declined. Turn on the **Request** toggle on a webhook in Settings, Notifications to hear about new requests; it is off for every existing webhook.

**Auto-approving requests.** Whether a request skips the queue is decided per account, with a system wide default behind it (#3900). Each requester has an **Auto-approve requests** control on the Users page with three choices: **Use default**, **Always** and **Never**, plus a line saying what that account gets today. The same choice is `PUT /api/v1/auth/users/{id}/auto-approve` with `{"enabled": true}`, `{"enabled": false}` or `{"enabled": null}` (use the default); anything else is refused with 400. The default is the `requests.auto_approve_default` setting, in Settings, Advanced. It is off, so nothing changes until an admin turns it on, and it is admin only to read and to write like the other settings that are not on the requester allow list. Turning it on covers every requester account that has no setting of its own, including requesters created later (OIDC first logins included); an account set to Always or Never ignores it. An account's setting is its own value when it has one, on any role; otherwise it is the default if the account is a requester, and no if it is an admin or a user.

Upgrading does not change any account. Every account that existed before this version keeps what it had: one that was on stays **Always**, one that was off stays **Never**. A deliberate off cannot be told apart from never having been touched, so those accounts are not treated as unset, and turning the default on later does not enable them. Only accounts created after the upgrade start on **Use default**; set an older account back to **Use default** to have it follow the system default.

The setting follows the account that owns the request. The default applies to requesters only: an admin or user account with no value of its own always queues, so with the default on, an integration using the API key (which makes its requests as the first admin unless it sends `forUser`) still queues its requests. An explicit Always or Never is honoured on any role, so an admin account that a Seerr style service uses can be set to Always. The Users page offers the control on requester accounts, and on an admin or user account only once it has a value of its own; an admin or user account with no value shows a dash that says the setting applies to requesters only. On an admin or user account the control offers Always and Never only, because there is no default for it to fall back to; to clear its value, send `{"enabled": null}` through the API. To set the first override on an admin or user account, send `PUT /api/v1/auth/users/{id}/auto-approve` with `{"enabled": true}` (Always) or `{"enabled": false}` (Never), which accepts any role. The value stays on the account if its role changes. A lookup error on the account or an unreadable default means no auto approval: the request waits for a person. With auto approval in effect, a request from that account runs the same claim and add an admin's Approve runs, straight away and with no deciding user recorded, so the already-in-the-library check, the stored-payload revalidation and the pending cap all still apply. A book request searches on add; an author request runs the ordinary catalogue sync. A request for a book the library already holds is auto-approved too (#3954), and it runs the same approval an admin would: when the book is not monitored, or monitored without the requested format, that format is monitored on the existing book and searched for, and only that book changes (the author and the author's other books are not touched). A format that is already on disk is not a request at all, since the create answers that the book is already in the library. The exception is a book an admin turned away, either with **Exclude** on the book page (or the author's bulk menu) or by marking it Skipped: that request waits in the queue and the book is left alone, because Excluded and Skipped are the two states Bindery records as a person's decision not to get a book. An unmonitored book that is neither is treated as not tracked, not as refused, because a book left unmonitored by an author's monitoring settings looks exactly like one an admin unmonitored by hand. The tradeoff: an auto approving account can therefore monitor and search a book an admin unmonitored by hand, bounded by the daily quota (`requests.max_pending_per_user`, 25 by default); Exclude the book to keep it out of reach. Before this change (#3898) every request for a book already in the library waited, so an upgrade changes that for accounts that auto approve. If the add fails the request stays pending in the queue rather than being lost.

The account gets the same `requests.max_pending_per_user` limit, whether the auto approval is its own or inherited from the default, as a daily ceiling: once it has had that many requests auto-approved since midnight UTC (approvals still in flight count too, so a burst of requests cannot overshoot it), the next one is left pending for a human, and the counter resets the next day. The limit defaults to 25. An auto-approved request does not fire the Request webhook, so an admin is not pinged for an item that was added without them; a request left pending, whether the add failed or the day's quota is spent, still notifies. The switch only affects the next request: anything already waiting stays waiting for a human.

**Requests made for another account.** A request front end that keeps its own users (a Seerr-style app talking to Bindery with the API key) can make each request as the person who asked, rather than as the first admin. `POST /api/v1/requests` accepts a `forUser` user id from an admin session or the API key, and from nobody else: any other caller that sends it gets 403. That includes a caller that `disabled` or `local-only` mode admits as admin without signing in, since there would be nobody to record as having asked; such an integration should send the API key. An admin who names their own id just makes their own request. The request is then that account's in every way: they own it, it counts against their `requests.max_pending_per_user`, it shows on their My requests, and an approval adds the books as theirs. Their own **Auto-approve requests** setting, or for a requester with none the system default, decides what happens next (an admin or user account with no setting of its own queues), with the daily ceiling, the pending cap and the already-in-the-library check all still applying; there is no way to approve on create. `forUser` takes the id from `GET /api/v1/auth/users`, not a username, so a rename does not move requests. `GET /api/v1/system/status` reports `"features": {"requestsForUser": true}` so an integration can tell a Bindery that accepts the field from an older one. The Requests page and the queue API record who actually asked: "made for them with the API key", or "made for them by" the admin whose session sent it. That is stored on the request itself, not in History, because History is the book owner's record and the request queue is admin information. No other route accepts `forUser`, and there is no general "act as this user" header.

**Requester restrictions hold in every auth mode.** `disabled` and `local-only` mode serve an anonymous caller (or, in `local-only`, any client on a private network) as the admin, but a request carrying a requester's own session is never elevated that way: it acts as the requester, and so does its OPDS access. Two things still act as the admin whatever cookie rides along: the API key, and, in those two modes, a caller who simply signs out, because the mode itself admits them. So a requester account only means something when the person cannot reach Bindery without signing in, which in practice is `enabled` or `proxy` mode.

New requests notify the **Request** webhook at most once an hour for the same item from the same person, so withdrawing and asking again does not repeat the alert, and at most 10 times an hour per requester; past that the requests are still stored and shown under Requests, only the webhook is skipped. Titles, authors and usernames in that webhook have mentions, Slack escapes, markdown links and link schemes neutralised, so nothing in them is clickable or pings a channel.

**Tenancy.** With `BINDERY_ENFORCE_TENANCY` off (the default), a requester's Library lists every book in the instance, whoever added it, and approved requests are simply part of the shared library. With it on, the Library lists the requester's own books plus unowned ones, which after an approval means what they asked for. Either way a requester only ever sees their own requests, and a request for a book another user already has with the formats asked for is refused as already in the library, because a book can only be in the library once. A request for an author is refused only when the requester can already see that author (with tenancy off, when anyone has it); with tenancy on, another user having the author does not stop the request, and approving it gives the requester their own copy of the author. A shared book (no owner) follows the same rule as the book routes. With tenancy on, a `requester` or `user` who asks for a format that a book they cannot change is missing (a shared book, or one another account holds) gets a request in the admin's queue (#4089). It is never auto approved, whatever the account's **Auto-approve requests** setting or the system default says, so the book is neither changed nor searched and the **Request** webhook fires as for any request left pending. That holds for a request an admin files for them with `forUser` too, because the approval would act as the requester. An admin approving it adds the format to the existing book, which keeps its owner, and searches if search on add is ticked. Asking for a format such a book already has on disk or monitors is still refused as already in the library. With tenancy off nothing changes.

## User management

### Creating a user

**Users → Add User** (admin only, via the people icon in the header), or via API:

```bash
curl -X POST http://bindery:8787/api/v1/auth/users \
  -H "X-Api-Key: <admin-api-key>" \
  -H "Content-Type: application/json" \
  -d '{"username": "alice", "password": "correct-horse-battery", "role": "user"}'
```

OIDC users are created automatically on first login — no pre-creation needed unless `BINDERY_OIDC_AUTO_PROVISION=false`.

### Listing users

```bash
curl http://bindery:8787/api/v1/auth/users \
  -H "X-Api-Key: <admin-api-key>"
```

Returns: `[{"id": 1, "username": "admin", "role": "admin", "createdAt": "2026-01-01T00:00:00Z", "autoApproveRequests": null, "autoApproveEffective": false}]`, with `email` and `displayName` present only when the account has them. The two auto approve fields are described under [Requester](#requester). Passwords and OIDC credentials are never returned.

### Updating a user

```bash
# Promote to admin
curl -X PUT http://bindery:8787/api/v1/auth/users/2/role \
  -H "X-Api-Key: <admin-api-key>" \
  -H "Content-Type: application/json" \
  -d '{"role": "admin"}'
```

```bash
# Make a requester
curl -X PUT http://bindery:8787/api/v1/auth/users/3/role \
  -H "X-Api-Key: <admin-api-key>" \
  -H "Content-Type: application/json" \
  -d '{"role": "requester"}'
```

### Deleting a user

```bash
curl -X DELETE http://bindery:8787/api/v1/auth/users/2 \
  -H "X-Api-Key: <admin-api-key>"
```

A user who owns nothing is deleted straight away. A user who owns library data is not: the request answers `409` with a `counts` object saying how much of each kind they own, and nothing is changed. The Users page does the same through a dialog that shows what the account owns and asks whether to keep the library (hand it to another user, or leave it with no owner so everyone sees it) or delete it too. Through the API, repeat the request with a `strategy`:

```bash
# Move it to another account
curl -X DELETE "http://bindery:8787/api/v1/auth/users/2?strategy=reassign&reassignTo=3" \
  -H "X-Api-Key: <admin-api-key>"

# Delete it
curl -X DELETE "http://bindery:8787/api/v1/auth/users/2?strategy=purge" \
  -H "X-Api-Key: <admin-api-key>"
```

- **`reassign`** hands every row the account owns, plus its history, to the account in `reassignTo`. Leave `reassignTo` out and the rows lose their owner, which makes them shared (with tenancy on, every user can see them and only an admin can change them). `reassignTo` must be an existing account other than the one being deleted.
- **`purge`** deletes the downloads, books, authors, import lists and history the account owns, along with any other rows recorded against it. Quality profiles, metadata profiles and root folders are instance wide and are kept under either strategy, even when this account created them. Books that other accounts (or nobody) own are kept, even when they sit under one of the account's authors. That author stays: it goes to the account that owns the remaining books, or becomes shared when they have several owners or one has no owner. The `counts` object reports these as `othersBooks` and `othersBookFiles`; they do not trigger the `409`, and the dialog tells you how many books are kept.

Under either strategy:

- The user's requests are deleted, even with `reassign`.
- Recommendations, dismissals and the user's Refresh all status are removed.
- Blocklist entries stay, with the record of who added them cleared. They are shown in the `counts` but do not trigger the `409`, so an account whose only data is blocklist entries is deleted at once.
- The last admin cannot be deleted: the request is refused with `400` and `cannot delete the last admin user`. If that admin owns data and you gave no strategy, the `409` comes first.
- You cannot delete the account you are signed in with: the request is refused with `409` before anything else is checked, whatever the `strategy`, and nothing is changed. Sign in as another admin to remove it. The exemption follows the credential: a request made with the API key, or let in as admin by the `disabled` or `local-only` auth mode, acts as the install rather than as a person, so it can still delete any account the last admin rule allows. That includes a signed in session that also sends a valid API key. The Users page disables Delete on your own row, and on the last admin's.

An unknown `strategy` or a `reassignTo` that is not a number answers `400`. `reassignTo` is ignored under `purge`. If the delete still finds rows pointing at the user, it answers `409` with `rows still reference this user` and nothing is deleted; that means a bug, so report it.

## Settings UI layout

Everyone sees the **General** tab (appearance, and the Security section, which is where a user changes their own password) and **About**. The auth mode, the API key, the session secret rotation and the OIDC providers render inside that Security section for admins only. Backups are under Logs. The remaining tabs are admin-only, in four groups:

- **Sources** — Indexers, Download Clients
- **Library** — Quality Profiles, Metadata Profiles, File Naming, Root Folders, Storage
- **Integrations** — Notifications, Calibre, Audiobookshelf, BookOrbit, Grimmory, API Keys
- **System** — Schedules, Import / Migrate, Blocklist, Logs, Advanced

Non-admins who open an admin tab are redirected back to General; admin API routes return 403. General shows a non admin only Appearance and Security. The sections that describe or configure the server (file naming, downloads, search, the default library location, storage, the library scan panel and the schedule intervals) live on the admin only File Naming, Storage and Schedules tabs, and the routes behind them, including `GET /system/storage`, `POST /library/scan` and `GET /library/scan/status`, answer 403 to anyone else. The settings API follows the same line: a non admin reading `GET /api/v1/setting` or `GET /api/v1/setting/{key}` gets only the handful of settings a user screen needs (whether Discover recommendations are on, the primary metadata provider, and the add author defaults: default root folder ids, default format and monitoring), and every other key is left out of the list or answers 404 as if it were unset. Filesystem paths, integration URLs and usernames, the telemetry install id and every operator knob stay with admins, as does `GET /grimmory/config`. Requests made with the API key count as admin and see every non secret setting. In the `disabled` and `local-only` auth modes every admitted request counts as admin, so this filter applies only once logins are enforced. Users are managed on the dedicated **Users** page (the people icon in the header), not inside Settings.

## CSRF tokens

Session cookie mutations pass two guards: the `X-Requested-With: bindery-ui` header, and a double submit `X-CSRF-Token`. Both must be present. v1.0 added the token alongside the header check rather than replacing it.

**Browser users:** the UI handles this transparently.

**API scripts using session cookies:** fetch a token first:

```bash
TOKEN=$(curl -s -b "bindery_session=<value>" \
  http://bindery:8787/api/v1/auth/csrf | jq -r .csrfToken)

curl -X POST http://bindery:8787/api/v1/author \
  -b "bindery_session=<value>" \
  -H "X-Requested-With: bindery-ui" \
  -H "X-CSRF-Token: $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"foreignAuthorId": "<id from /search/author>", "authorName": "Ursula K. Le Guin"}'
```

**API scripts using `X-Api-Key`:** CSRF is not required — API-key requests bypass the check entirely. Existing automation continues to work without changes.

## See also

- [docs/troubleshooting-auth.md](troubleshooting-auth.md) — consolidated symptom→cause→fix table for all auth phases
- [docs/DEPLOYMENT.md#environment-variables](DEPLOYMENT.md#environment-variables) — `BINDERY_ENFORCE_TENANCY` and other runtime knobs

## Troubleshooting

| Symptom | Cause | Fix |
|---------|-------|-----|
| User B can see User A's authors or books via the API | `BINDERY_ENFORCE_TENANCY` is unset — this is the documented default behaviour, not a bug | This is expected when tenancy enforcement is off: all authenticated users share one library view. To partition library data per user, set `BINDERY_ENFORCE_TENANCY=true` and restart. (Admins can access all users' data regardless of this flag, by design.) |
| In `local-only` mode, requests from outside the LAN are served without a login | Bindery is behind a reverse proxy or ingress and `BINDERY_TRUSTED_PROXY` is unset, so the proxy's own private address is taken as the client IP | Set `BINDERY_TRUSTED_PROXY` to the proxy's IP or CIDR so the real client IP is resolved from `X-Forwarded-For`, or switch to `enabled` mode. The startup log carries the same warning. |
| `DELETE /auth/users/{id}` answers 409 with a `counts` object | The user owns library data, and Bindery will not guess whether to keep or delete it | Repeat the request with `?strategy=reassign` (optionally `&reassignTo=<id>`) to move the data, or `?strategy=purge` to delete it (see "Deleting a user" above). |
| `403 Forbidden` on an API call that worked before v1.0 | Session-cookie mutations now require `X-CSRF-Token` | Switch callers to `X-Api-Key` auth (CSRF-exempt), or add a `GET /auth/csrf` preflight to your script (see "CSRF tokens" above). |
| Admin locked out: no admin account exists or all admins deleted | User row has `role='user'` or all admin rows were removed | Recover via direct DB update: `sqlite3 /config/bindery.db "UPDATE users SET role='admin' WHERE username='<your-username>';"`. The Bindery image has no shell or `sqlite3`, so `kubectl exec` / `docker exec` cannot run it. On Docker or a bare install, run it from the host; no restart is needed there. On Kubernetes, scale Bindery to zero first (the PVC is ReadWriteOnce), run it from a helper pod that has `sqlite3` and mounts `bindery-config` (for example `alpine`, then `apk add sqlite`; busybox has no `sqlite3`), then scale back up. |
| OIDC user auto-provisioned as `user` but should be `admin` | `BINDERY_OIDC_ADMIN_GROUP` not set, so the IdP group is never consulted | Set `BINDERY_OIDC_ADMIN_GROUP` to the IdP group name (and `BINDERY_OIDC_GROUP_CLAIM` if your IdP emits groups under a non-default claim). To promote a single existing account without group mapping: `PUT /api/v1/auth/users/{id}/role` with `{"role": "admin"}`. |
| Non-admin user can reach admin settings page in UI | Browser cached a pre-v1.0 session or route bundle | Hard-refresh the page (`Ctrl+Shift+R`). If it persists, log out and back in. The backend enforces role checks regardless of what the UI renders. |
