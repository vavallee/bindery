# Storage layout and hardlinking

## Recommended layout: a single /data mount

Mount one volume so downloads and the library sit on the **same filesystem**:

```
/data
  /downloads    completed downloads (your download clients write here)
  /media        your library (Bindery writes here)
```

This is the standard *arr layout. It matters because **hardlinks only work within a single filesystem** — if downloads and library are separate mounts, Bindery cannot hardlink between them.

## Import modes

Set the import mode in **Settings → File Naming**.

| Mode | Extra disk | Seeding | Notes |
|---|---|---|---|
| **auto** *(default)* | none / doubled | kept | Recommended. Hardlinks when the download folder and library share a filesystem (no extra disk), otherwise copies (doubled). The source stays in place either way, so torrents keep seeding. Picks hardlink or copy automatically per download. |
| **hardlink** | none | kept | Forces hardlinking for torrents. The completed file is linked into the library instantly; the download client keeps seeding the same data on disk. Requires downloads and library on one filesystem. |
| **copy** | doubled | kept | Forces copying. Use when downloads and library are on different filesystems. Copies into the library and leaves the download in place so it can keep seeding. |
| **move** | none | **broken** | Moves the file out of the download location, so a torrent can no longer seed it. Only suitable for Usenet, or when you do not seed. |
| **external** | none | kept | Hands off to a sibling tool (Calibre, CWA, Grimmory, Storyteller). Bindery stops after grabbing; the external tool processes and places the file, then Bindery reconciles it on the next library scan. Can drop the file into a configured watch folder, filled by copy (the default) or hardlink, set alongside the drop folder fields. |

### A different mode for audiobooks

**Audiobook import mode** (`import.audiobook.mode`), just under the mode buttons, lets audiobooks use a mode of their own. It defaults to **Same as ebooks**, which is how every install behaved before it existed: one mode for every download. Pick any of the modes above to override it for audiobooks only; the **Import Mode** buttons then apply to ebooks.

The setup this exists for is Calibre-Web-Automated plus Audiobookshelf. CWA accepts `m4b` too, so with a single External mode it would file audiobooks into the Calibre library where Audiobookshelf never sees them. Instead:

- **Import Mode** `External`, **Drop folder** `/cwa-book-ingest`: ebooks are handed to CWA.
- **Audiobook import mode** `Copy` (or `Hardlink`, or `Auto`): audiobooks are placed in `BINDERY_AUDIOBOOK_DIR` (or the author's audiobook root folder), and Bindery triggers the Audiobookshelf library scan as usual.

`Copy` works on any storage, including an Unraid mergerfs pool where hardlinks fail. The reverse split works too, as does External for both with a separate **Audiobook drop folder** (`import.audiobook.drop_folder`); when that is empty audiobooks use the ebook drop folder. Layout and Placement for the drop folder apply to both formats. The mode is decided per download from its files, or from the format you pick in manual import.

To check a real setup, press **Diagnose** on a download client in **Settings → Download Clients**. It tries a real hardlink from each folder that client's grabs land in (ebook and audiobook, when they differ) to every library folder and reports one row per pair, with the reason when a link fails (different filesystems, separate Docker bind mounts that share a device ID, or a filesystem that refuses links). Every pair is probed on its own, so two bind mounts of the same filesystem are caught even though they report the same device ID. Bindery only runs the probe when the client's folder, after the path remap, is under a configured download or library folder.

If you pick **hardlink** on a setup that cannot hardlink — separate Docker volume mounts for downloads and library are the usual cause, and they look like sibling paths — the selector warns right under the buttons and says why. Imports still work; they just copy. Put both under one mount, or use **auto**, which makes that decision per download.

## Multi-disc audiobook flattening

Some audiobook releases arrive as nested disc folders with repeated track names, for example `Disc 1/Track 01.mp3`, `Disc 1/Track 02.mp3`, `Disc 2/Track 01.mp3`. Audiobook players that sort each disc folder independently (or treat repeated `Track 01` names as duplicates) play these in the wrong order.

Enable **Settings → File Naming → Flatten multi-disc audiobooks** to import such a download into a single flat folder. The toggle only appears when the mode audiobooks use (the Audiobook import mode, or Import Mode when that is Same as ebooks) is Copy or Hardlink; on Auto, switch the mode to see it, then switch back, because the stored setting is kept either way. Tracks are renamed to `Part 001.ext`, `Part 002.ext`, … in disc-then-track order. Disc numbers are detected from folder names like `Disc 1`, `Disk 02`, `CD 3`, `Part 4`, `Del 2`, also after the title (`Fjellvinden CD1`, `Fjellvinden_Cd 01`); track numbers from file names like `Track 01.mp3`, `Chapter 02.mp3`, or a leading `01 - Title.mp3`. Root-level sidecars (cover art, cue sheets) are carried across.

Guarantees:

- **Off by default.** Single-disc audiobooks and downloads with no disc folders are never altered.
- **Never in external mode.** Flattening renames files, so it only ever places via copy or hardlink. In `copy` and `hardlink` mode the source is left untouched. In `move` mode Bindery flattens by copying and then removes the source folder, the same copy-then-delete contract move mode already uses, which is why move mode cannot seed. Only what reached the library is deleted: a flatten carries the tracks and the root-level sidecars, so when the download also holds other files inside its subfolders (a booklet, a cover per disc, an archive volume), or a sidecar could not be copied, those files stay in the download folder and the log names them. In `external` mode the setting is ignored and the existing whole-folder behaviour applies.
- **Seeding preserved in copy and hardlink mode.** The source download is copied or hardlinked, never renamed in place, so it keeps seeding.

## Audiobooks whose files share no folder

A torrent sometimes reports book files that sit directly at a shared download root, or spread across sibling folders with no single folder below the root containing them all. Moving that root would drag in unrelated downloads, so Bindery places those files one at a time into the book's destination folder instead.

A torrent with a folder of its own is not that case, even when its files sit in sibling disc folders (`Book/CD1/01.mp3`, `Book/CD2/01.mp3`): the torrent's folder is placed whole, disc folders included, as with any other audiobook folder, and the flattening option above applies. qBittorrent only reports a shared root for a torrent added without a root folder.

Per-file placement flattens: every file keeps its own name and lands directly in the destination. If two of the reported files have the same filename but different contents, they would both claim the same destination path and one would replace the other.

Bindery checks for that before it creates anything. When two files would collide, the import is blocked with a message naming both source paths and the destination they share, and nothing is written: no destination folder, no partially placed tracks. Both files stay in the download folder untouched.

To import such a download, either rename one of the files at the source and retry, or use **Import → From a folder** to place the files by hand.

## Audiobook folders that contain other books

An audiobook is tracked as its whole folder. A box set folder such as `Series 1-4/`, with a subfolder per volume, can therefore hold files that other books also track, either as individual tracks or as a subfolder of their own.

Deleting a book with its files, deleting one of its files, and the stale copy cleanup after a reassign never remove a file that another book tracks, and never remove a file that sits under a folder another book tracks. This holds even when the other book's folder row belongs to a book that no longer exists, because refusing to delete is the safe answer when ownership is unclear. Bindery logs the skipped path and leaves it on disk. The one exception is a book's own ebook file: when the book itself tracks that exact file as its ebook, deleting the book, its ebook format or that file removes it even if it sits inside another book's folder.

What you will see:

- Deleting a whole book or a whole format reports success and leaves the protected files behind. Once both books are deleted, the emptied folder stays on disk too. Remove them by hand when you are sure which book they belong to.
- Deleting a single file that sits under another book's folder is refused with a 409 that says another book owns it, unless it is this book's own tracked ebook file, which is removed. Removing it without `delete=true` still works: that only stops tracking the file and never touches the disk.

Folders are compared as written in the database, after cleaning `.` and `..` and ignoring a trailing slash. A library that spells the same folder with different letter case, or with Windows style backslashes (some SMB shares), is not covered by this protection.

## Download folders

| Variable | Purpose |
|---|---|
| `BINDERY_DOWNLOAD_DIR` | Where completed downloads land. Default `/downloads` (none on Windows). |
| `BINDERY_AUDIOBOOK_DOWNLOAD_DIR` | Optional separate folder for audiobook downloads. Falls back to `BINDERY_DOWNLOAD_DIR`. |
| `BINDERY_DOWNLOAD_PATH_REMAP` | Comma separated `from:to` pairs mapping the paths your download client reports onto the paths Bindery sees. Needed when the two containers mount the same storage at different paths. |
| `BINDERY_LIBRARY_DIR` | Ebook library destination. |
| `BINDERY_AUDIOBOOK_DIR` | Audiobook library destination. |

A download folder can sit inside the library folder (for example
`/data/audiobooks/.torrents`, so imports hardlink on the same filesystem and
torrents keep seeding). The library scan leaves it out: it skips known junk
folders such as `.torrents`, `.Trash-*` and `.incomplete`, the configured
download folders, and any folder holding a `.binderyignore` file, so torrent
copies are never listed as unmatched books or imported a second time. Other
folders that start with a dot are scanned, since a book folder can be named
that way (`.hack Sign`). To leave one out, put a `.binderyignore` file in it.

## Default audiobook root folder

Settings > Root Folders has two default pickers: **Default root folder** for ebooks and **Default audiobook root folder** for audiobooks. Either one takes priority over its env var, so you can leave `BINDERY_AUDIOBOOK_DIR` unset and choose the folder in the UI instead, which is handy on the Windows binary. Removing a root folder that is a default also clears that default, and Bindery falls back to the env var.

The two are independent: the ebook default never moves audiobooks, and the audiobook default never moves ebooks.

## Per-author audiobook root folder

By default, every author's audiobooks are imported to the global audiobook destination: the **Default audiobook root folder** when one is set, otherwise `BINDERY_AUDIOBOOK_DIR`, which itself falls back to the ebook library when unset. You can override that destination for a single author.

Open the author, click **Edit**, and use the **Audiobook root folder** selector in the Edit Author modal:

- Pick any configured root folder to send **that author's** audiobooks there instead of the global audiobook destination.
- Leave it on **Use global audiobook folder** to fall back to the Default audiobook root folder, then `BINDERY_AUDIOBOOK_DIR`.

The Add Author dialog shows the same picker when the media type includes audiobooks, preselected with the Default audiobook root folder.

This is a separate setting from the author's ebook **Root folder** — choosing a custom ebook root never changes where the author's audiobooks land, and vice versa. That keeps audiobooks out of the ebook tree even when an author has a custom ebook root.

The override applies wherever Bindery decides an audiobook's location: regular imports of completed downloads, Library Scan matching, and the Audiobookshelf importer's file-visibility checks. When the per-author audiobook root is unset, all of those fall back to the Default audiobook root folder, then the global audiobook directory.

## Torrent vs Usenet folders

There is **no per-protocol download folder setting**, and you do not need one. Each download client (qBittorrent, SABnzbd, NZBGet) decides where it places completed files in its own configuration, so they are already separate.

Point them at subfolders of a common root — for example `/data/downloads/torrents` and `/data/downloads/usenet` — set `BINDERY_DOWNLOAD_DIR` to that root, and Bindery reads each completed download from the path the client reports. Bindery accepts completed downloads anywhere at or under `BINDERY_DOWNLOAD_DIR`, so there is no need to consolidate them into one folder.

### What is left of a Usenet job after import

A SABnzbd or NZBGet download in Auto, Hardlink or Move mode is imported by moving its files (nothing seeds from a finished Usenet job), and Bindery then removes the job's history entry in the client. Once every book file in the job has landed in the library, Bindery also deletes the job's own folder, together with the release extras it came with: `.nfo`, `.diz`, `.sfv`, `.srr`, `.srs`, `.url`, `.txt`, `.jpg`, `.jpeg`, `.png`, `.gif`, `.nzb`, `.par2`, `.opf`, `.md5`, `.sha1`, `.log`, plus `Thumbs.db`, `.DS_Store` and `desktop.ini`. It stays careful about it:

- The folder is kept whole if it holds anything else: a book file that was not imported, a file of any other type, or a symlink. A `.txt` big enough to be a book counts as a book here, not as an extra. The log says once, at INFO, which file kept it.
- Nothing is removed after a partial or failed import.
- It only ever works inside the job's own folder. It refuses a folder that is or contains `BINDERY_DOWNLOAD_DIR`, `BINDERY_AUDIOBOOK_DOWNLOAD_DIR`, a library or root folder, or one of the client's completed folders: the one for no category, the ones for the ebook and audiobook categories set on the client in Bindery, and the one for the category the client reports for this job (which differs when the job was recategorised in the client). That matters for a SABnzbd category ending in `*`, which puts jobs straight into the category folder. Bindery asks the client for each of those folders, and if any lookup fails (an NZB only SABnzbd API key, a relative `complete_dir`, a category SABnzbd does not know, or the client simply not answering) it leaves the job folder in place.
- Folders the client builds some other way are not known to Bindery. If a SABnzbd sorter files single file jobs into a folder shared between jobs (one per author, say), the release extras of other jobs in that folder can be removed with it. Books are never removed this way, because any book file keeps the folder.
- Torrent downloads are never touched this way, in any mode, because the client may still be seeding them.
- Copy mode keeps the job's files where they are, as before.

## RAR-packed torrent releases

Some releases, scene audiobooks especially, are packed as a RAR set: `Title.part1.rar`, `Title.part2.rar`… or `Title.rar`, `Title.r00`, `Title.r01`…. Bindery does not unpack RAR or 7z archives. For Usenet that is never a problem, since SABnzbd and NZBGet unpack a job before they report it complete. For torrents, run an unpacker next to Bindery. A `.zip` in a Usenet job is the one archive Bindery unpacks itself, see [Troubleshooting](Troubleshooting-Wiki.md#waiting-for--to-be-extracted).

[unpackerr](https://github.com/Unpackerr/unpackerr) is the usual choice. Point a **folder** watch at the torrent download folder with:

- `move_back = true`, so the extracted files land in the torrent's own folder, where Bindery looks, rather than a sibling `_unpackerred` folder;
- `delete_original = false`, so the archive stays. In copy or hardlink mode the torrent then keeps seeding; a moved torrent cannot seed anyway.

A lighter alternative is qBittorrent's *Run external program on torrent finished* (Options → Downloads), with a command that runs `unrar x` on the torrent's first volume into the torrent's folder.

While a completed download holds only an archive, the Queue shows it as waiting for the archive to be extracted. Bindery spends no import retries on it, and imports it as soon as the extracted files appear, without the archive volumes. What happens to the volumes depends on the import mode. In copy and hardlink mode they never go into the library and stay with the client, so seeding is unaffected. In **move** mode, which cannot seed anyway, a whole folder move (an audiobook folder, or a multi-disc or template-named flatten of its top level files) carries the volumes along with the folder into the library rather than deleting them. The exception is a per-file move, such as an ebook release or an audiobook placed file by file: only the book files move and the volumes stay in the download folder. Keeping `delete_original` off so the torrent keeps seeding only helps in copy or hardlink mode. If nothing extracts it within about 30 minutes, the download is blocked with a message naming the archive; once you have extracted it, use **Retry import** on the Queue page. This needs a download client that reports the torrent's own folder, such as qBittorrent with a root folder, Deluge or rTorrent. Transmission reports its shared download folder, so Bindery imports only the files it lists, and an archive-only torrent is blocked with *No book files in this torrent* (see [Troubleshooting](Troubleshooting-Wiki.md#no-book-files-in-this-torrent)).
