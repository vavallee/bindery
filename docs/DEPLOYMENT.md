# Deployment

This is the canonical reference for running Bindery in production. For a five-minute taste, the [README's Quick Start](../README.md#quick-start) is faster. For operational topics that change out-of-band with code (reverse proxy recipes, community-contributed setups, troubleshooting stories), see the [project wiki](https://github.com/vavallee/bindery/wiki).

## Docker

```bash
docker run -d \
  --name bindery \
  -p 8787:8787 \
  -v /path/to/config:/config \
  -v /path/to/books:/books \
  -v /path/to/downloads:/downloads \
  ghcr.io/vavallee/bindery:latest
```

**Image tracks:**

| Tag | Meaning |
|-----|---------|
| `:latest` | Most recent tag push. It follows the last `v*` tag built, including a release candidate or a patch release for an older minor, whereas `:X` and `:X.Y` follow the newest stable release of their line. Moves when a `v*` release tag is pushed and its image is built, never on a merge to `main`. It is pushed as soon as the tag's image builds, before the release smoke test and binary build finish, so pin `:X.Y.Z` if you want a release that has cleared every step |
| `:X.Y.Z` / `:vX.Y.Z` | Specific release, both spellings are published. The Helm chart pins the un-prefixed form |
| `:X.Y` / `:vX.Y` | Newest patch release of one minor version, for example `:1.57`. Follow it to get bug fixes without new features. A release candidate (`-rc1`) never moves it |
| `:X` | Newest stable release of one major version, for example `:1`, and `:2` once a version 2 exists. A release candidate or a patch release for an older minor (a backport) does not move it. There is no `:vX` spelling |
| `:edge` | Head of `main`, rebuilt on every merge. Unreleased: it has passed CI but not the release gates |
| `:development` | Bleeding edge from the `development` branch |
| `:sha-<hash>` | Per-commit image, published for every branch and tag build. Pin for rollback |

The same image is published to Docker Hub as `vavallee/bindery`, tag for tag, if you prefer that registry. Both are multi-arch manifests covering `linux/amd64` and `linux/arm64`, so Docker pulls the right one on a Pi 4 or 5, an arm64 NAS, or an x86 server without any tag suffix.

## Docker Compose

```yaml
services:
  bindery:
    image: ghcr.io/vavallee/bindery:latest
    container_name: bindery
    ports:
      - 8787:8787
    volumes:
      - ./config:/config
      - /media/books:/books
      - /media/downloads:/downloads
    environment:
      - BINDERY_LOG_LEVEL=info
    restart: unless-stopped
```

## Kubernetes (Helm)

```bash
helm install bindery charts/bindery \
  --set image.tag=latest \
  --set persistence.config.storageClass=longhorn \
  --set ingress.enabled=true \
  --set ingress.host=bindery.example.com
```

Every ingress template is gated on `ingress.enabled`, which defaults to false, so setting only `ingress.host` renders nothing. `ingress.type` selects what gets rendered: `traefik` (the default) emits a Traefik `IngressRoute`, `standard` emits a portable `networking.k8s.io/v1` Ingress you configure with `ingress.className`, `ingress.annotations` and `ingress.tls`.

For GitOps, [`argocd/application.example.yaml`](../argocd/application.example.yaml) is a starting point for an ArgoCD `Application`. Copy it into your own repo and replace the placeholder host, NFS server and media path. It uses `ingress.type: standard`, because the default Traefik `IngressRoute` carries a hardcoded `traefik-internal` ingress class annotation.

### Sharing a volume with another app

`extraVolumes`, `extraVolumeMounts` and `affinity` take plain Kubernetes syntax and are empty by default, so the rendered manifests are unchanged unless you set them. Use the first two to mount an existing claim that another app also mounts, for example one tree holding downloads, a drop folder and the library, so hardlinks and atomic renames work across all three:

```yaml
extraVolumes:
  - name: shared
    persistentVolumeClaim:
      claimName: bookorbit-shared
extraVolumeMounts:
  - name: shared
    mountPath: /data
affinity:
  podAffinity:
    requiredDuringSchedulingIgnoredDuringExecution:
      - labelSelector:
          matchLabels:
            app.kubernetes.io/name: bookorbit
        topologyKey: kubernetes.io/hostname
```

A ReadWriteOnce claim only attaches on one node, so when another pod mounts the same claim, set `affinity` (here a pod affinity) so both pods land on the same node. Point the matching Bindery paths at the mount with `env`, for example `BINDERY_LIBRARY_DIR: /data/books` and `BINDERY_DOWNLOAD_DIR: /data/downloads`.

For a worked BookOrbit setup that uses this, see [BookOrbit integration](BookOrbit-Integration-Wiki.md#on-kubernetes).

The chart can also render a Prometheus Operator `ServiceMonitor` and `PrometheusRule` and a Grafana dashboard, all off by default. See [monitoring.md](monitoring.md) for what to set and the suggested alert thresholds.

### Health checks

Bindery answers `GET /api/v1/health` with 200 once it is serving. The container image declares its own Docker `HEALTHCHECK` that calls the binary's `healthcheck` subcommand against that endpoint, so `docker ps` shows a health column and Compose `depends_on: { bindery: { condition: service_healthy } }` works with no extra configuration. `GET /api/v1/health/ready` also runs a trivial query on Bindery's database connection and returns 503 when the connection is closed or unusable or the driver returns an error. It does not detect a damaged, deleted or unreadable database file, because that query does not read any table, so it cannot see truncation or deletion. Results are cached for one second. A database that is just busy (a library scan, a large import or a VACUUM holding Bindery's single connection past the two second check) still answers 200, with `"busy":true` in the body, so a long job never takes the pod out of the Service. Both routes need no credentials, and `/health/ready` returns only a status word, never the cause. The Helm chart's readiness probe uses `/health/ready`, so a pod whose database connection is broken drops out of the Service without being restarted. Its liveness probe stays on the static `/api/v1/health` (and its startup probe on a TCP check), because restarting the pod on a slow disk fixes nothing. The Docker `HEALTHCHECK` stays on `/api/v1/health` for the same reason. `hooks.postsyncSmoke` adds an ArgoCD PostSync job that fails the sync if the endpoint does not answer. Under `BINDERY_URL_BASE` the path moves under the prefix. The built in Docker `HEALTHCHECK` follows it, but update any probe you configure yourself.

See [`charts/bindery/values.yaml`](../charts/bindery/values.yaml) for all configuration options.

### PodSecurityStandards namespace label

The chart's `securityContext` already satisfies Kubernetes' `restricted` policy (non-root user, read-only root filesystem, all capabilities dropped, `seccomp: RuntimeDefault`). To enforce this at the namespace level so that no chart override or future operator can weaken it, label your namespace before installing:

```bash
kubectl label namespace bindery \
  pod-security.kubernetes.io/enforce=restricted \
  pod-security.kubernetes.io/enforce-version=latest
```

`restricted` is the recommended setting. If you run a sidecar or init container that requires elevated privileges, use `baseline` instead — it blocks only the most critical misconfigurations (host namespaces, privileged mode) while permitting containers that need capabilities Bindery itself doesn't use.

The label belongs on the namespace, not in the chart, because Helm charts should not create or mutate namespaces they're installed into.

## Metrics

Bindery serves Prometheus metrics at `/metrics` on the same port as the UI, with no authentication, so keep it off any publicly reachable side of a reverse proxy. [metrics.md](metrics.md) lists every metric, its labels and what it means.

## Unraid (Community Applications)

Bindery is in Community Applications. On the **Apps** tab, search for
"bindery" and pick the entry by vavallee, which reads
[`vavallee/unraid-templates`](https://github.com/vavallee/unraid-templates).
An older community copy from the Selfhosters repository is listed too; both
install the same image. The template's source is
[`.github/unraid/bindery.xml`](../.github/unraid/bindery.xml).

Defaults the template provides: bridge networking, port `8787`,
`--user 99:100` (Unraid's `nobody:users`), and three prefilled mounts,
`/mnt/user/appdata/bindery → /config`, `/mnt/user/Books → /books` and
`/mnt/user/downloads/bindery → /downloads`, plus an optional `/audiobooks`
mount with no default host path. Fill that one in and set
`BINDERY_AUDIOBOOK_DIR=/audiobooks` if you want audiobooks kept apart from
ebooks. If you change `BINDERY_PUID`
or `BINDERY_PGID`, also change the matching half of `--user` in **Extra
Parameters** — the container fail-fast-validates the pair on startup.

## Binary

Pre-built archives are attached to every [Release](https://github.com/vavallee/bindery/releases) for:

| OS | Architectures | Runs on |
|----|---------------|---------|
| Linux | amd64, arm64, armv7, armv6 | x86_64 servers, Raspberry Pi 4 / 5 (64-bit), Pi 2 / 3 (32-bit), Pi Zero / 1 |
| macOS | amd64, arm64 | Intel Macs, Apple Silicon |
| Windows | amd64, arm64 | x86_64 desktops, Windows on ARM |

Pick the archive matching your platform, verify against `bindery_<version>_checksums.txt`, extract, and run.

From the first release after v1.40.0, every archive and the checksums file also carry a signed [SLSA build provenance](https://slsa.dev/spec/v1.0/provenance) attestation, the same kind the container image has. A checksum only proves the file matches the list next to it; the attestation proves the file was built by this repository's release workflow from the tagged commit. With the GitHub CLI:

```bash
gh attestation verify bindery_<version>_linux_amd64.tar.gz --repo vavallee/bindery
```

From v1.40.1 the same attestation is also attached to the release as `bindery_<version>.intoto.jsonl` (a Sigstore bundle covering every archive and the checksums file), so you can verify against that file instead of fetching the attestation from GitHub's API:

```bash
gh attestation verify bindery_<version>_linux_amd64.tar.gz --repo vavallee/bindery \
  --bundle bindery_<version>.intoto.jsonl
```

Each archive also has an SPDX SBOM (`<archive>.sbom.spdx.json`) beside it on the release.

Each archive also carries `LICENSE` and `THIRD_PARTY_LICENSES.md` — the licenses
and NOTICE files of everything statically linked into the binary and embedded in
the web UI bundle. The container image has the same two files at `/LICENSE` and
`/THIRD_PARTY_LICENSES.md`; if you redistribute Bindery, redistribute those with
it.

### Linux

```bash
tar -xzf bindery_<version>_linux_amd64.tar.gz
./bindery
```

Database and backups land in `/config/` by default so the same binary slots into existing Docker / Helm deployments. Override with `BINDERY_DB_PATH` / `BINDERY_DATA_DIR` if you don't want `/config` (bare-metal users running as non-root will need to).

### macOS

```bash
tar -xzf bindery_<version>_darwin_arm64.tar.gz   # or _amd64 for Intel Macs
./bindery
```

On first run the database resolves to `~/Library/Application Support/Bindery/bindery.db`. The app respects `BINDERY_DB_PATH` / `BINDERY_DATA_DIR` if you want them elsewhere.

Keep both on a local disk. On macOS, SQLite locks a file on an SMB or AFP share with a system call that the SQLite library Bindery ships cannot make yet, and the attempt ends the process (#4515). Bindery therefore checks first:

- `BINDERY_DB_PATH` on an SMB or AFP share: Bindery refuses to start and says so. The database is written to and needs real locks, so there is no safe way to open it there.
- `BINDERY_DATA_DIR` on an SMB or AFP share: creating, checking or restoring a backup fails with an error, because backups live under it. That includes the backup Bindery takes before an upgrade applies database migrations, so an upgrade stops at startup with that error unless `BINDERY_PRE_MIGRATION_BACKUP=off` is set.
- A Calibre library on an SMB or AFP share: the import works, read without locks. See the Calibre notes in the [User Guide](User-Guide-Wiki.md).

A share mounted read-only is not affected, and neither are Linux, Docker or Windows. This goes away once the SQLite library has a release with the missing call.

Gatekeeper may flag the unsigned binary; allow it in **System Settings → Privacy & Security** (the "bindery" entry shows up under "Security" after the first blocked launch).

### Windows

Unzip `bindery_<version>_windows_amd64.zip` (or `_arm64.zip` for Windows on ARM) and double-click `bindery.exe`. On first run the database resolves to `%APPDATA%\Bindery\bindery.db`.

If the console window closes instantly, open `cmd` and run the binary from there so the error message stays readable:

```cmd
cd %USERPROFILE%\Downloads\bindery_<version>_windows_amd64
bindery.exe
```

SmartScreen will warn about the unsigned binary on first launch — choose **More info → Run anyway**. Signed Windows builds are on the roadmap.

Folders and file paths typed into Settings, and new root folders, need a drive
letter or a UNC share, such as `C:\books` or `\\server\books`. A rooted path
without one, such as `\books` or `/books`, is no longer accepted there. Values
already saved keep working, and the environment variables are not checked this
way.

#### Setting environment variables on Windows

Paths without a drive letter, such as the `/books` default, resolve against whichever drive Bindery started on. Set `BINDERY_LIBRARY_DIR` (and `BINDERY_AUDIOBOOK_DIR` if you keep audiobooks apart) to real folders before your first import. If editing environment variables is a hassle, you can instead add your folders under Settings > Root Folders and pick them as the **Default root folder** and **Default audiobook root folder**; those UI defaults take priority over the env vars. The Windows binary has no default `BINDERY_DOWNLOAD_DIR`. Left unset, Bindery sends no save path with a grab, so the client uses its category or default folder, and the qBittorrent health check only asks that the category's folder exists on this machine. Set it when you want Bindery to check that the client saves where you expect, or to bulk import from that folder.

Pick one of these:

- **Command Prompt**, saved for your account:

  ```cmd
  setx BINDERY_LIBRARY_DIR "D:\Books"
  setx BINDERY_DOWNLOAD_DIR "H:\Downloads"
  ```

- **PowerShell**, saved for your account:

  ```powershell
  [Environment]::SetEnvironmentVariable('BINDERY_LIBRARY_DIR', 'D:\Books', 'User')
  [Environment]::SetEnvironmentVariable('BINDERY_DOWNLOAD_DIR', 'H:\Downloads', 'User')
  ```

- **The settings dialog**: open Start, type `environment`, choose **Edit environment variables for your account**, and add each variable under *User variables*.

- **A launcher**: save this as `bindery.bat` next to `bindery.exe` and start Bindery from it. The values apply to that launch only.

  ```bat
  @echo off
  set "BINDERY_LIBRARY_DIR=D:\Books"
  set "BINDERY_DOWNLOAD_DIR=H:\Downloads"
  "%~dp0bindery.exe"
  ```

`setx`, PowerShell and the dialog only reach programs started afterwards, and `setx` does not change the window it ran in. Close that window and open a new one (or sign out and back in) before starting Bindery, and restart Bindery if it was already running. Bindery reads its environment once, at startup.

#### Download client in Docker, Bindery native on Windows

A client running in Docker reports paths from inside its container, such as `/downloads/.Completed/Some Book`. Bindery on Windows sees the same folder under a drive letter, so give the download client a path remap (**Settings → Download clients**) from the container path to the Windows folder:

```
/downloads:H:\Downloads
```

With that rule, `/downloads/.Completed/Some Book/book.epub` is read from `H:\Downloads\.Completed\Some Book\book.epub`. Write the container side exactly as the client reports it, forward slashes and letter case included. The same pair in `BINDERY_DOWNLOAD_PATH_REMAP` covers every client at once.

### Resolved paths logged at startup

Every launch emits a `"starting bindery"` JSON log line containing the resolved `dbPath` and `dataDir`. If the binary can't write to them, `db.Open`'s preflight will name the directory and the required UID so you can fix the permission without guesswork.

The frontend is embedded in the binary via `go:embed` — no separate static-file hosting needed.

### File deletes stay inside your roots

Deleting a book or an author with its files removes only files inside a root folder, `BINDERY_LIBRARY_DIR` or `BINDERY_AUDIOBOOK_DIR`, after resolving symlinks on both sides. A root that is itself a symlink to another volume works, but a symlink inside a root that points outside it is not followed. A path outside every root is skipped with a warning in the log (`path containment: refusing to delete file`) and the database row is still removed. With no root at all every file delete is refused until one is set; a default install cannot reach that state, because `BINDERY_LIBRARY_DIR` defaults to `/books`. A Calibre library that lives outside your roots is not covered by deletes from Bindery, as before.

A book whose registered path is a folder is removed with its files only when every file in it is accounted for as one book's: at most one audio file, at most one ebook, no book files both directly in it and in a subfolder, and no other file than that book's own cover and metadata (not the author's or series' art, and not a video). Otherwise the book is deleted and the folder and its files stay on disk, with `book delete: the book is deleted but its registered folder and every file in it stay on disk` in the log and an `X-Bindery-Files-Kept` response header. This includes an ordinary audiobook of several mp3 tracks. See [Troubleshooting](Troubleshooting-Wiki.md#a-book-is-registered-to-a-folder-shared-with-other-books).

An audiobook import is refused (the download goes to Import blocked, nothing is moved or copied) when the folder the download client reports is a library folder (`BINDERY_LIBRARY_DIR`, `BINDERY_AUDIOBOOK_DIR`, a root folder), a folder that contains one, or `BINDERY_DOWNLOAD_DIR` / the audiobook download folder itself. A job folder inside the download folder, and a folder inside a library (Fix match, manual import), import as before.

**Linked author folders.** If an author folder in your library is a symlink to another disk (`/books/Author -> /mnt/disk2/Author`), the file's real location is `/mnt/disk2/Author/...`, which is outside `/books`. Add the target (`/mnt/disk2` or the folder you link to) as an additional root folder (Settings, Root Folders), otherwise deleting a book from Bindery removes the row and leaves its files on disk, with the warning above in the log.

## Caching and large downloads behind a reverse proxy

The web app's build files under `/assets/` carry a content hash in their name, and Bindery serves them with `Cache-Control: public, max-age=31536000, immutable`. A proxy or CDN in front of Bindery may cache them for as long as it likes, because a new release changes the names. Nothing else is cached this way: `index.html` is `no-store`, and files such as the favicon and the manifest carry no cache headers, so clients fetch them again. If your proxy rewrites `Cache-Control` on `/assets/`, leave the long lifetime alone.

Book downloads (`/api/v1/book/{id}/file` and the OPDS equivalent) are not bound by Bindery's 120 second response limit, so a large audiobook can take as long as the client needs. Bindery only drops a download when the client has stopped taking data for five minutes. Downloads honour `Range` requests, so a client can resume. An audiobook folder comes down as a zip that stores the audio, ebook and image files uncompressed, since they are compressed already. Entry names in that zip have backslashes and control characters replaced with `_` and a leading `C:` style drive prefix defanged, so an extractor that treats them as path separators cannot write outside its target folder. If a proxy sits in front, make sure its own read and send timeouts (`proxy_read_timeout` and `proxy_send_timeout` in nginx) are long enough for a slow link, and consider turning proxy response buffering off for that path.

**Uploading an EPUB from Wanted.** The Upload EPUB action on the Wanted page sends the file as one `multipart/form-data` POST to `/api/v1/book/{id}/epub`, up to 32 MiB. nginx refuses request bodies over 1 MB by default and answers 413, so allow at least `client_max_body_size 33m;` for that location (or the whole server block), and raise `client_body_timeout` and `proxy_read_timeout` if your uplink is slow. Caddy has no body limit by default; if you set one, use `request_body { max_size 33MB }`. Traefik has none by default; if you use the buffering middleware, set `maxRequestBodyBytes` to at least 34603008. Bindery gives this route 15 minutes to read the upload instead of its usual short timeouts, and stages the file under the `tmp` folder next to the database (`BINDERY_DB_PATH`) before importing it, deleting it afterwards on every outcome.

**Post quantum key exchange.** Bindery's outbound HTTPS connections use the hybrid X25519MLKEM768 key exchange whenever the other side supports it, with nothing to configure. Bindery does not serve TLS itself, so for the connection from the browser it depends on your proxy and its version: Caddy offers it by default from 2.10, and nginx offers it when it runs on OpenSSL 3.5 or newer with `ssl_ecdh_curve` left at its default.

## Running as a specific UID/GID

Bindery ships on a [distroless/static-debian13:nonroot](https://github.com/GoogleContainerTools/distroless) base. The image has no shell, no `gosu`, and no entrypoint hook — it cannot switch user at runtime the way LinuxServer.io images do. If you need the container to own files as your media-library user (e.g. `1000:1000`), launch it with that UID/GID directly.

### Docker

```bash
docker run -d \
  --user 1000:1000 \
  -e BINDERY_PUID=1000 \
  -e BINDERY_PGID=1000 \
  ...
  ghcr.io/vavallee/bindery:latest
```

### Docker Compose

```yaml
services:
  bindery:
    image: ghcr.io/vavallee/bindery:latest
    user: "1000:1000"
    environment:
      - BINDERY_PUID=1000
      - BINDERY_PGID=1000
```

### Kubernetes

```yaml
spec:
  template:
    spec:
      securityContext:
        runAsUser: 1000
        runAsGroup: 1000
        fsGroup: 1000         # makes mounted volumes owned by GID 1000
      containers:
        - name: bindery
          env:
            - { name: BINDERY_PUID, value: "1000" }
            - { name: BINDERY_PGID, value: "1000" }
```

### Sanity-check semantics

`BINDERY_PUID` / `BINDERY_PGID` are **sanity checks, not user switchers.** If you set them but forget the `--user` / `runAsUser` side, Bindery fails fast at startup with a log line that shows exactly what flag was missing — replacing the usual silent `permission denied` on `/config` or the library mount. Leaving both unset skips the check entirely (Bindery runs as the default non-root UID `65532` from the distroless base).

### Sharing a library through a default ACL

Bindery creates the author, book and audiobook folders with mode `0750`. When the parent folder has a **default POSIX ACL** (the kind `setfacl -d` sets, used to let a second service such as Audiobookshelf write into the same library), Linux ignores the umask for new folders and ANDs the requested mode with the ACL. A `0750` request turns the new folder's ACL `mask::` into `r-x`, and the mask caps every named user and group entry, so the other service can read the folder but not write into it (for example, saving a `cover.jpg` fails). The ACL you set is fine. Bindery's mode argument was overriding it (#4175).

`BINDERY_DIR_MODE=inherit` fixes that. Bindery asks `mkdir` for `0777` and never calls `chmod`, so the filesystem decides the result:

- with a parent default ACL, the ACL decides. Your named entries keep the rights you gave them, and `other` stays whatever the ACL says;
- with no default ACL, the process umask decides.

That second case needs care. **Without an ACL and with the usual `022` umask, `inherit` gives `0755`, so every local account can read the library**, which is more open than the `0750` default. With umask `000` and no ACL it gives `0777`, so every local account can write to it; that happens on bare metal when Bindery is started from a shell or a NAS package manager with umask `000`. Containers normally run with umask `022`. On bare metal, pair `inherit` with `UMask=0027` in the systemd unit so new folders come out `0750` when there is no ACL:

```ini
[Service]
Environment=BINDERY_DIR_MODE=inherit
UMask=0027
```

Files follow the same rule without any setting. The importer creates files with `0666` and leaves the result to the umask or the parent default ACL, so a named ACL entry on a file keeps its rights too (#4213). With the usual `022` umask and no ACL, files still come out `0644`.

Prefer a named user entry for the other service over giving a group write access. Group write widens access to every member of the group, and on a shared host that can be a general group such as `users`. If you do use a group, make it a dedicated group that holds only the services that need the library.

Example for Bindery and Audiobookshelf sharing `/srv/media/audiobooks`, where Audiobookshelf runs as UID `1001` and Bindery as UID `1000`. Set the ACL on the host once, for existing content and as the default for new folders:

```bash
setfacl -R -m  u:1001:rwX /srv/media/audiobooks
setfacl -R -d -m u::rwx,g::r-x,o::---,u:1001:rwx /srv/media/audiobooks
```

Then tell Bindery to leave the mode to the ACL:

```yaml
services:
  bindery:
    user: "1000:1000"
    environment:
      BINDERY_DIR_MODE: inherit
      BINDERY_AUDIOBOOK_DIR: /audiobooks
    volumes:
      - /srv/media/audiobooks:/audiobooks
```

Check with `getfacl /srv/media/audiobooks/<author>` after the first import: `mask::` should be `rwx` and the named entry effective. `inherit` only applies to folders Bindery creates, so folders that already exist keep their mask until you run the `setfacl -R -m` line above. The filesystem must support ACLs and, for a network share, the server must honour them.

## Storage layout and hardlinks (single mount)

Bindery imports in **`auto`** mode by default: it hardlinks when the completed download and the library destination are on the **same filesystem**, and copies otherwise. A hardlink is instant, uses no extra disk, and lets a torrent keep seeding from the original path. This is the recommended layout.

The catch: "same filesystem" is decided by the OS device ID *inside the container*. Two separate bind mounts get different device IDs even when they point at the same host filesystem, so a hardlink across them fails and Bindery falls back to **`copy`** (which doubles disk usage and logs a warning). To get hardlinks, the download directory and the library directory must live under **one mount**, as subpaths of it.

This is the [TRaSH-Guides](https://trash-guides.info/Hardlinks/Hardlinks-and-Instant-Moves/) layout the rest of the \*arr stack uses: mount a single volume (e.g. `/data`) and point everything at subpaths of it. The download client mounts the **same** volume at the **same** path, so no path remap is needed either.

### Docker Compose

```yaml
services:
  bindery:
    image: ghcr.io/vavallee/bindery:latest
    volumes:
      - /mnt/storage:/data          # ONE mount for downloads + library
    environment:
      - BINDERY_DOWNLOAD_DIR=/data/downloads/complete
      - BINDERY_LIBRARY_DIR=/data/books
      - BINDERY_AUDIOBOOK_DIR=/data/audiobooks

  sabnzbd:
    image: lscr.io/linuxserver/sabnzbd:latest
    volumes:
      - /mnt/storage:/data          # SAME volume at the SAME path
    # SABnzbd's complete dir -> /data/downloads/complete
```

### Kubernetes (Helm `values.yaml`)

```yaml
nfs:
  enabled: true
  server: 192.168.1.4
  path: /volume1/MEDIA
  mountPath: /data
env:
  BINDERY_DOWNLOAD_DIR: /data/downloads/complete
  BINDERY_LIBRARY_DIR: /data/books
  BINDERY_AUDIOBOOK_DIR: /data/audiobooks
```

> **Don't point a library/download dir at an unmounted path.** `BINDERY_LIBRARY_DIR` / `BINDERY_DOWNLOAD_DIR` / `BINDERY_AUDIOBOOK_DIR` must resolve *inside* a mounted volume. A dir that isn't backed by a volume writes to ephemeral container storage and is lost on restart. The chart's stock defaults (`/downloads`, `/books`) are placeholders — override them to subpaths of your real mount.

> **Importing from somewhere else.** To import from a folder that is neither a library root nor a download dir (an old library, an archive disk), mount it into the container and add it under Settings, File Naming, Import source folders (`import.source_folders`). It is not a root folder, never a destination for authors and never scanned as a library, and Bindery never writes new files into it. Importing in move mode (`import.mode=move`) does remove the imported files from it, and an imported audiobook folder is removed whole, so picking the source root as that folder deletes the root. Mount the folder read only if you want a move to fail instead of delete, or use copy or hardlink mode. Admin only, the path must exist inside the container, at most 32 paths, and a path that resolves to `/` or to Bindery's own data or database folder is refused.

> **Bindery writes into the download folder for one thing, and only when you turn it on: ZIP files.** SABnzbd and NZBGet leave a `.zip` alone, so with the setting on, when a usenet job holds only one, Bindery unpacks it in place (setting `import.extract_zip`, **off by default**, Settings, File Naming: an operator opts in). It does so only for a job folder that resolves inside `BINDERY_DOWNLOAD_DIR`, `BINDERY_AUDIOBOOK_DOWNLOAD_DIR` or the Bindery side of a path remap, so the download folder must be writable by Bindery's user for it to work (on a read only mount the extraction fails and the download waits as it does for a RAR). Torrents and Soulseek folders are never written to. RAR and 7z are not unpacked. Limits and details are in [Troubleshooting](Troubleshooting-Wiki.md#waiting-for--to-be-extracted).

If you genuinely can't use a single mount (the download client mounts the share at a different path than Bindery), keep them separate and use [path remapping](#path-remapping-multi-container--multi-pod-setups) below — but note imports will then **`copy`**, not hardlink.

### Shared ebook + audiobook folder (Storyteller layout)

Storyteller (and similar read-along tools) wants a book's ebook and its audio
files in **one folder**. Bindery already produces exactly that when
`BINDERY_LIBRARY_DIR` and `BINDERY_AUDIOBOOK_DIR` point at the same path —
which is the default: leave `BINDERY_AUDIOBOOK_DIR` unset and audiobooks use
the library dir. Both default naming templates share the
`{Author}/{Title} ({Year})` prefix, so the audiobook import creates
`Author/Title (Year)/` with the audio files inside, and the ebook import
places its file in that same folder:

```
/data/books/Ursula K. Le Guin/A Wizard of Earthsea (1968)/
├── A Wizard of Earthsea - Ursula K. Le Guin.epub
├── wizard_earthsea_01.m4b
└── cover.jpg
```

No extra configuration needed, just don't split the two dirs if you want the
shared layout. It applies whether the audiobook arrives as a folder of tracks
or as a single file such as a lone `.m4b`. A file already in the book's folder
is never overwritten by the merge: a same named file is skipped and named on
the import's History entry.

Two settings opt out of the merge: **Flatten multi-disc audiobooks** and a
per-file audiobook naming template both keep the historical behaviour and place
the audiobook in a sibling `Title (2)` folder. So does a download whose
audiobook files do not share a folder of their own, which Bindery places file
by file. A lone audiobook file such as a single `.m4b` still merges with a
naming template set; it is named from the template, and a file already there
under that name is skipped the same way.
(For handing files to Storyteller's *watch folder* instead,
see [Handing off to another library tool](#handing-off-to-another-library-tool-cwa-calibre-storyteller).)

The per-file audiobook naming template (`naming.audiobook_file_template`)
renames a single-file audiobook too, whether it arrives as a lone `.m4b` or as
a folder holding one track, and **Rename files** proposes the same name for one
already in the library. `{Part}` decides how it reads. In a group with its own
text, such as `{Title}{ - Pt. Part:3}.{ext}`, the group is left out for a single
file (`The Shining.m4b`) and numbered for several (`Doctor Sleep - Pt. 001.m4b`).
Written bare, as in the default `{Title} - Part {Part:3}.{ext}`, the single file
is numbered as part 1 (`The Shining - Part 001.m4b`). Inside a group every word
that is a token name is read as the token, so write `Pt.` rather than `Part` for
the label there.

### `BINDERY_DOWNLOAD_DIR` is not a watch folder

A common misreading: `BINDERY_DOWNLOAD_DIR` does **not** mean "all completed
downloads must land here" — Bindery never scans it to discover finished
downloads. Import paths come from the **download client's API, per job**: when
SABnzbd or qBittorrent reports a job complete, it also reports where the files
are, and Bindery imports from that reported path. The env var is used for:

- startup validation and the Settings → Storage storage-health panel,
- the hardlink probe (whether imports can link instead of copy),
- the save path Bindery submits with qBittorrent grabs (and the category
  save-path warning in Settings),
- manual/bulk import's default scan location.

So the TRaSH split-tree layout — separate `/data/torrents` and `/data/usenet`
trees, one per client — works as-is. Point `BINDERY_DOWNLOAD_DIR` at whichever
completed folder is your primary (or the common parent); each client's own
reported paths drive the actual imports.

## Path remapping (multi-container / multi-pod setups)

When Bindery and your download client run in **separate containers**, they typically mount the same storage volume at different paths. Bindery needs to read the files the download client just completed, but the path the client reports (e.g. `/downloads/complete/My.Book`) doesn't exist inside Bindery's container.

Set a download-client path remap in **Settings → Download clients** or set the global `BINDERY_DOWNLOAD_PATH_REMAP` fallback to a comma-separated list of `from:to` pairs. Bindery applies a longest-prefix match to every path the download client reports, replacing the matched prefix before it tries to access the file. A per-client remap takes precedence when it matches the reported path; the global env var still applies as a fallback.

The same remaps also run in reverse, with the same precedence, when Bindery tells a client where to save a grab. rTorrent always gets a download directory, and qBittorrent gets a save path when the client has no category set. That directory is Bindery's download folder (`BINDERY_DOWNLOAD_DIR`, or `BINDERY_AUDIOBOOK_DOWNLOAD_DIR` for audiobooks) translated into the client's path: by the client's own remap when it covers that folder, otherwise by `BINDERY_DOWNLOAD_PATH_REMAP`. With `BINDERY_DOWNLOAD_PATH_REMAP=/data:/downloads` and no client remap, rTorrent is told to save into `/data`. Bindery 1.40.0 and earlier applied only the client's own remap here, so with just the global remap set the client was sent Bindery's `/downloads`. Transmission is the exception: it is never sent Bindery's folder. An audiobook grab is sent the audiobook category as the download directory when that is an absolute path, otherwise the ebook category when that is absolute, otherwise nothing, and the torrent lands in Transmission's default folder.

The download client **Test** button and the 15 minute health check look at the folder a grab actually lands in, the same one **Diagnose** reports: for rTorrent, and for a qBittorrent client with no category, the folder it is sent, and for qBittorrent with a category the folder that category saves to. A qBittorrent category with an empty save path saves to the default save path plus the category name, and a relative one under the default save path. qBittorrent creates that folder on its first download, so until then the check is satisfied by its parent. Earlier releases checked rTorrent's own default directory and qBittorrent's default save path instead, so a working setup whose default folder Bindery cannot see was reported as broken ([#2664](https://github.com/vavallee/bindery/issues/2664)). Because Bindery sends rTorrent its own download folder, the check now confirms Bindery can read that folder, not that rTorrent writes to the same storage; if grabs never import, run **Diagnose** on the client.

When **Test** warns that Bindery cannot read the folder, and the client is qBittorrent, NZBGet or rTorrent, the warning gains a **Suggest a path remap** panel. It shows the folder the client reports and offers Bindery's own folders as the other half: the download folder (`BINDERY_DOWNLOAD_DIR`), the audiobook download folder (`BINDERY_AUDIOBOOK_DOWNLOAD_DIR`), the library folders and any root folders. Each is labelled as the ebook download folder, the audiobook download folder or a library folder. Pick one and the panel previews a sample path before and after the remap. **Apply this remap** saves it on the client through the normal edit route, then runs Test again; that Test is what confirms the folder exists, the panel does not check it first. An existing rule with the same client side path is replaced, because when two rules have equally long client paths the first one wins, and other rules are kept. If the client reports the same path Bindery already uses, the panel does not offer a remap that would change nothing. It says to mount the client's storage into the Bindery container at that path instead. A path that contains a comma or a colon cannot be written in the remap syntax, so for those the panel only says so and the rule has to be written by hand. Nothing is applied until you press that button, and Test itself never changes a setting. SABnzbd, Transmission and Deluge do not report a fixed completed folder, so they never show the panel; write the remap by hand for those. A Windows drive or share on the client side works the same way, for example `S:\Downloads:/data/downloads`.

On the way out the global remap matches every client, because its right side is Bindery's own folder. If the global remap is written for one client (say SABnzbd sees Bindery's `/downloads` as `/data`) and an rTorrent or category-less qBittorrent mounts Bindery's folder at the same path, give that client an identity path remap, `/downloads:/downloads`. A client remap that covers the folder always wins, even when it maps it to itself, so that client keeps being sent `/downloads`. **Diagnose** on the client warns when the global remap produced the folder it sends while the client's own default save folder sits on Bindery's path, which is what that setup looks like. If the client really keeps that storage at the remapped path, ignore the warning.

Per-client remaps are stored on each download client, so separate qBittorrent / SABnzbd / NZBGet instances can map different mount points. Existing download clients keep an empty remap after upgrade, which preserves the previous global-only behavior until you add a client-specific value.

For a per-client remap, open **Settings → Download clients**, edit the client, and set **Download client path remap**. To see what a remap actually resolves to, press **Diagnose** on the client: it reports where that client says ebook and audiobook grabs land, which remap applies, and whether Bindery can read the result. The left side is the path the client reports; the right side is the path Bindery can read. For qBittorrent this normally means mapping the qBittorrent category save path or torrent content path to Bindery's download mount. Example: if qBittorrent reports `/downloads/books/My.Book` and Bindery sees that same folder as `/media/books/My.Book`, set `/downloads:/media/books`.

**Common scenario — SABnzbd or qBittorrent and Bindery on the same NAS storage, different mount points:**

| Container | NAS path | Mount point |
|-----------|----------|-------------|
| Download client | `/volume1/MEDIA` | `/downloads` |
| Bindery | `/volume1/MEDIA` | `/media` |

The download client reports `/downloads/complete/My.Book`; Bindery remaps to `/media/complete/My.Book`.

### Windows download client, Bindery on Linux or Docker

A download client running on Windows reports a drive path such as `S:\Downloads`. Bindery cannot mount anything at that location, so a path remap is **required** here, not optional. Put the Windows path on the left, exactly as the client reports it, and Bindery's own path on the right.

| Side | Path |
|------|------|
| qBittorrent on Windows 11 | `S:\Downloads` |
| Bindery in Docker on Ubuntu | `/mnt/Storage/Downloads` |

```
S:\Downloads:/mnt/Storage/Downloads
```

Notes for this topology:

- The drive letter's colon is not the pair separator. `S:\Downloads:/mnt/Storage/Downloads` is one pair, not two.
- Either separator works on the Windows side. `S:/Downloads:/mnt/Storage/Downloads` is equivalent, and matching ignores case, so `s:\downloads` also matches.
- Map the folder the client actually saves into, not a subfolder Bindery creates. If qBittorrent's category saves to `S:\Downloads\bindery`, the pair above still resolves it to `/mnt/Storage/Downloads/bindery`.
- Bindery's side keeps forward slashes in the result, and the reverse direction (the save path Bindery hands qBittorrent when it grabs a torrent) is rebuilt as a Windows path automatically.
- Hardlinks cannot cross this boundary, so imports **copy**. Budget disk space accordingly.

**Network shares** work the same way. A client that saves to `\\nas\downloads` (or `//nas/downloads`) maps with `\\nas\downloads:/mnt/Storage/Downloads`. The server and share name match without regard to case, and a share on the right hand side (for example the Calibre push remap `/books:\\nas\media\books`) is rebuilt with its leading `\\` intact. Write both the server and the share: `\\nas` on its own is rejected. A share address is more reliable than a mapped drive letter for anything running as a Windows service or a desktop app like Calibre, because a drive letter mapped in one session can be invisible to another.

### Docker Compose

```yaml
services:
  sabnzbd:
    image: lscr.io/linuxserver/sabnzbd:latest
    volumes:
      - /mnt/media:/downloads        # NAS/share mounted at /downloads

  bindery:
    image: ghcr.io/vavallee/bindery:latest
    volumes:
      - /mnt/media:/media            # same share, different mount point
    environment:
      - BINDERY_DOWNLOAD_PATH_REMAP=/downloads:/media
```

### Kubernetes (Helm `values.yaml`)

```yaml
env:
  BINDERY_DOWNLOAD_PATH_REMAP: /downloads:/media

nfs:
  enabled: true
  server: 192.168.1.4
  path: /volume1/MEDIA
  mountPath: /media
```

Multiple remaps are separated by commas: `BINDERY_DOWNLOAD_PATH_REMAP=/sab/complete:/media/complete,/qbit:/media/qbit`. Longest prefix wins, so more-specific rules take precedence over shorter ones.

For qBittorrent, Bindery also sends a save path when submitting torrent grabs. If a per-client remap is configured, Bindery inversely maps `BINDERY_DOWNLOAD_DIR` or `BINDERY_AUDIOBOOK_DOWNLOAD_DIR` back to qBittorrent's mount point before submitting the torrent. The Settings page checks the configured qBittorrent category and warns when its save path does not map to Bindery's expected download folder.

After fixing a path or category mismatch, use **Queue → Retry import** on an `importFailed` (or `importBlocked`) item. This is also the right action after manually moving the completed torrent in qBittorrent to a path Bindery can read. Bindery resets the import retry counter and imports from the existing completed download, so the release does not need to be grabbed or downloaded again.

A remap is **not** needed just because a torrent's save path does not exist yet. With qBittorrent's temp/incomplete directory enabled (`Session\TempPathEnabled=true`), the final save path is only created when the download finishes and qBittorrent moves the payload out of the temp directory. Bindery waits for the download client to report the torrent complete and its payload in place before importing, and does not spend import retry attempts while there is nothing at the path — so a slow download is never terminally blocked for being slow. If the files never turn up at all (the client keeps calling the download complete while nothing is on disk), Bindery stops waiting after about thirty minutes and marks the item `importBlocked` with the path it checked, so it can be retried or grabbed again rather than sitting in the Queue indefinitely.

## Handing off to another library tool (CWA, Calibre, Storyteller)

Calibre only knows about books recorded in its `metadata.db`, so a file placed in the Calibre library folder is invisible to Calibre and to CWA. If a separate tool manages your library there are three distinct topologies. Pick by who owns the library directory. The [Calibre integration guide](Calibre-Integration-Wiki.md) compares them in detail and has the troubleshooting.

**1. Bindery owns the library, register each import with Calibre.** Bindery places the imported file in its library (`hardlink`/`copy`/`move` mode) and then tells Calibre about it, either by running `calibredb add` or by posting to the Bindery Bridge plugin inside a Calibre container. Calibre copies the file into its own library, so it exists twice. Set **Settings, Calibre tab, Write integration** (`calibre.mode`). The official distroless image does not ship `calibredb`; the plugin needs the Bindery library mounted into the Calibre container too (or `calibre.push_path_remap`). Changing the mode, the plugin URL, the API key or the remap takes effect on the next import, with no restart. **Test connection** asks a Bindery Bridge 0.6.0 or newer whether it can actually see the library root and names the remap when it cannot.

Covers are one extra mount. When the bridge supports them Bindery sends a cover path next to the book path, and those files live under `BINDERY_DATA_DIR` (`covers/` and `calibre-covers/`), not under the library. For a plugin mode book to arrive with Bindery's artwork, the Calibre container needs to be able to read that directory as well, at the same path or through a remap pair that covers it. Without it the book still lands; it just keeps whatever cover is embedded in the file.

**2. Bindery owns the library, mirror a copy to CWA.** Bindery places the imported file in its library *and* additionally copies it into a Calibre-Web-Automated ingest folder, always a copy under the flat file name, ebooks only. Set **Settings, Calibre tab, Calibre-Web-Automated (CWA), Ingest folder path** (`cwa.ingest_path`). Use this when Bindery keeps its own library and you just want CWA to also see new ebooks. It is independent of topology 1 and does not run in `External` import mode.

**3. An external tool owns the library (drop folder).** Bindery does *not* write into the library; instead it renames the finished download into a drop folder and lets the other tool ingest it and produce the managed copy. This is the right setup for "Bindery, then `/cwa-book-ingest`, then CWA writes `/books`", for Calibre auto ingest, and for Storyteller's watched folder. Configure under **Settings, File Naming tab**, with **Import Mode** set to `External`; the drop folder fields appear underneath:

- **Drop folder**: the watch folder the other tool ingests from (e.g. `/cwa-book-ingest`). Empty disables the drop and Bindery just hands off in place (the file stays in the download dir).
- **Layout**: `flat` (each book file the download carries, sanely named, in the folder root, what most watch folder tools expect) or `templated` (recreate the `{Author}/{Title (Year)}/…` tree inside the drop folder).
- **Placement**: `copy` (default; safest, since the ingesting tool usually deletes what it consumes) or `hardlink` (disk free, same filesystem only). The download source is never moved, so torrents keep seeding.

**Reorganize and External mode.** Because the external tool owns the layout, Reorganize does not run silently on files of a format in External mode: the preview shows a warning and the apply call returns a 409 (`reorganize_external_mode`) unless the request carries `confirmExternalMode: true`, which the Rename files dialog sends once you tick its confirmation box. Formats in a managed mode are unaffected.

Ebooks and audiobooks do not have to share this. **Audiobook import mode** (`import.audiobook.mode`, default **Same as ebooks**) gives audiobooks their own mode, and **Audiobook drop folder** (`import.audiobook.drop_folder`, empty uses the drop folder above) gives them their own folder when that mode is External. For Calibre-Web-Automated plus Audiobookshelf, set Import Mode `External` with the CWA ingest folder as the drop folder, and the audiobook import mode to `Copy` (works on any storage, including mergerfs) or `Hardlink`: ebooks go to CWA, audiobooks go to `BINDERY_AUDIOBOOK_DIR` and Bindery triggers the Audiobookshelf scan. See [Storage and hardlinks](Storage-And-Hardlinks-Wiki.md#a-different-mode-for-audiobooks).

Before anything is placed in the drop folder, Bindery runs the same language check and content check (`import.ebook.content_check`, `import.audiobook.content_check`) a managed import runs, with the same policy (#3945). In `warn` mode, the default, the file is still dropped and the finding is logged and shown on the drop's History row. In `block` mode, or when the file's language is not allowed by the author's metadata profile, nothing is dropped: the download is parked as blocked with the same message, the release is blocklisted and the book stays Wanted. A manual import (Match to book, Import from a folder) is never refused by these checks, as in a managed import. With no drop folder (hand off in place) nothing is placed and the checks do not run. Before this fix, External mode skipped both checks.

An EPUB uploaded from the Wanted page (admin only) follows the same rule: with Import Mode `External` and a drop folder, the uploaded file is placed in that folder, the request answers 202 and the book stays Wanted until the library scan finds the managed copy. With `External` and no drop folder, or in any other mode, the upload is copied straight into the library. Audiobook only books cannot take an upload, and a book that already has an ebook is refused with 409 before any of the file is read. An upload is always placed by copy, whatever the drop placement setting says, and is never held by pair gating: the admin chose this one file. The 409 and 400 refusals are sent before the body is read, so a browser still sending a large file can report a network error instead of the message.

Bindery parks the download as *handed off* and reconciles the managed copy the external tool lands in `BINDERY_LIBRARY_DIR` on the next **library scan** (so the library dir must still point at where the external tool ultimately writes). When that scan matches a file to the same book and format as the download, and the file changed on disk after the hand off, the download becomes imported and a Book imported History row is written (#4257). The test is the file's change time, so a copy or move that keeps the old modification time still counts; on Windows the modification time is used, and such a row stays in the queue until removed. For a book wanted in both formats, `import.drop_pair_gating` (off by default, `import.drop_pair_gating_timeout_hours` as the escape hatch) holds the first format until its sibling arrives so a paired reader such as Storyteller ingests them together (#942). Gating only holds a format when its sibling is also handed off; with audiobooks imported into the library, ebooks drop straight away.

## Environment variables

The OIDC and reverse proxy variables (`BINDERY_LOCAL_AUTH_ENABLED`, `BINDERY_OIDC_REDIRECT_BASE_URL`, `BINDERY_OIDC_AUTO_PROVISION`, `BINDERY_OIDC_DEFAULT_ROLE`, `BINDERY_OIDC_EMAIL_LINK`, `BINDERY_OIDC_ADMIN_GROUP`, `BINDERY_OIDC_GROUP_CLAIM`, `BINDERY_OIDC_<ID>_CLIENT_SECRET` (a provider's client secret, for example `BINDERY_OIDC_KEYCLOAK_CLIENT_SECRET` for provider id `keycloak`, kept out of the database) with the optional `BINDERY_OIDC_<ID>_ISSUER` that binds it to one issuer (always set it with the secret; without it an admin can point the provider at another issuer and receive the secret), `BINDERY_PROXY_AUTH_HEADER`, `BINDERY_PROXY_AUTO_PROVISION`) are documented in [OIDC](auth-oidc.md) and [proxy auth](auth-proxy.md).

Several variables below have a database equivalent that overrides them once it is set. **Settings, Advanced tab** lists every setting Bindery stores, with its type, its default, the values it accepts and whether a change needs a restart, so you can see which keys an install actually has a row for. It is admin only, it never shows a credential's value, and the keys most installs need still have their own tab.

| Variable | Default | Description |
|----------|---------|-------------|
| `BINDERY_PORT` | `8787` | HTTP server port |
| `BINDERY_URL_BASE` | _(empty)_ | URL path prefix when hosting Bindery under a reverse-proxy subpath (e.g. `/bindery`). Accepts a bare path or full URL — only the path component is used. No trailing slash needed. See the [Reverse-proxy & SSO wiki](https://github.com/vavallee/bindery/wiki/Reverse-proxy-and-SSO) for Nginx / Caddy / Traefik examples. |
| `BINDERY_DB_PATH` | `/config/bindery.db` on Linux; `%APPDATA%\Bindery\bindery.db` on Windows; `~/Library/Application Support/Bindery/bindery.db` on macOS | SQLite database path. The database file and its `-wal` and `-shm` files are created with mode 0600; existing ones are tightened at startup. |
| `BINDERY_DATA_DIR` | `/config` on Linux; `%APPDATA%\Bindery` on Windows; `~/Library/Application Support/Bindery` on macOS | Config directory. Backups live here, as do the proxied cover cache (`image-cache/`, evicted after 30 days and refetched on demand) and the covers Bindery owns outright (`covers/`, the `cover.jpg` copied from each book of an imported Calibre library, never evicted). Keep it on persistent storage. |
| `BINDERY_LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error` |
| `BINDERY_API_KEY` | _(empty)_ | **Seed only.** Bootstraps the initial API key on first launch if set; after that the key lives in the database and can be regenerated from the UI. |
| `BINDERY_DOWNLOAD_DIR` | `/downloads` on Linux and macOS; unset on Windows (see [Setting environment variables on Windows](#setting-environment-variables-on-windows)) | Where the download client places completed downloads. **Not a watch folder** — per-job import paths come from the client's API; this feeds validation, storage health, the hardlink probe, and qBittorrent save paths (see [above](#bindery_download_dir-is-not-a-watch-folder)). Manual/bulk import may also read from here (and from `BINDERY_AUDIOBOOK_DOWNLOAD_DIR`), so a migration backlog sitting in the download folder can be scanned and attached in bulk. |
| `BINDERY_AUDIOBOOK_DOWNLOAD_DIR` | falls back to `BINDERY_DOWNLOAD_DIR` | Separate watch folder for audiobook downloads; set this when your download client routes audiobook grabs to a dedicated category/path |
| `BINDERY_LIBRARY_DIR` | `/books` (on Windows this has no drive letter, so set it to a real folder) | Destination for imported ebook files. **In `External` import mode this is not a write target** — Bindery does not place files here; it scans this directory to reconcile the managed copy your external tool produces, so it must point at where that tool ultimately writes (not the drop/ingest folder, and not `metadata.db`). See [Handing off to another library tool](#handing-off-to-another-library-tool-cwa-calibre-storyteller). |
| `BINDERY_AUDIOBOOK_DIR` | falls back to `BINDERY_LIBRARY_DIR` | Destination for imported audiobook folders. Same `External`-mode caveat as `BINDERY_LIBRARY_DIR`: in external mode it is the directory Bindery scans to reconcile audiobooks the external tool places, not a write target. You can skip it and pick a **Default audiobook root folder** under Settings > Root Folders instead; when both are set the UI default wins. Audiobooks go to the author's own audiobook root folder first, then the Default audiobook root folder, then `BINDERY_AUDIOBOOK_DIR`, then `BINDERY_LIBRARY_DIR`. The ebook default root folder is never used for audiobooks. The library scan still walks only the two env var dirs, so a root folder outside them is a place to put files, not a place Bindery scans for untracked ones. |
| `BINDERY_DIR_MODE` | `0750` | Mode for the author, book, audiobook, metadata-opf and drop-folder handoff directories the importer **creates**. Already-existing directories are left as they are. Accepts one of `0700`, `0750`, `0755` (leading zero optional) or `inherit` (any case); anything else, including `0770`, `0775` and `0777`, logs a warning at startup and keeps the `0750` default. The numeric modes survive the usual `022` umask, so under that umask the value you set is the mode the directories get. A stricter umask can still tighten it (with `027`, `0755` lands as `0750`), so check with `ls -ld` after the first import if group or world access matters. Relax it when your storage rewrites client IDs server-side (NFS squash/mapall) or other programs need to read the library. `inherit` asks `mkdir` for `0777` and never chmods, so the parent's default POSIX ACL decides the mode, or the process umask when there is no ACL. It exists for a library shared with another service such as Audiobookshelf through a default ACL, where a `0750` request collapses the ACL mask to `r-x` (#4175). With no ACL and umask `022` it yields `0755`, readable by every local account, so on bare metal set `UMask=0027` in the systemd unit. See [Sharing a library through a default ACL](#sharing-a-library-through-a-default-acl). |
| `BINDERY_ENHANCED_HARDCOVER_API` | `true` | Set to `false` to disable token-backed Hardcover series search, linking, catalog diffs, and missing-book fill even when an admin enables the feature in Settings. |
| `BINDERY_DOWNLOAD_PATH_REMAP` | _(empty)_ | Global comma-separated `from:to` pairs rewriting paths reported by download clients into paths Bindery can access. Per-client path remaps in Settings take precedence when they match. Longest-prefix match wins. See [Path remapping](#path-remapping-multi-container--multi-pod-setups). |
| `BINDERY_PUID` | _(unset)_ | Sanity check — see [Running as a specific UID/GID](#running-as-a-specific-uidgid) |
| `BINDERY_PGID` | _(unset)_ | Sanity check — same as `BINDERY_PUID` for the primary GID |
| `BINDERY_COOKIE_SECURE` | `auto` | Session cookie `Secure` flag policy. `auto` (default) flips the flag on when TLS is detected directly or via `X-Forwarded-Proto: https`; `always` forces it on (use when your reverse proxy doesn't forward the header); `never` forces it off (legacy plain-HTTP installs). This also decides whether the OIDC login flow can use its `__Host-` cookie prefix, which browsers grant only to a `Secure` cookie and which is what stops someone else starting a login flow in your browser. If TLS terminates at a proxy that does not forward `X-Forwarded-Proto`, set `always` rather than leaving OIDC on the weaker cookie; `never` gives that protection up entirely. |
| `BINDERY_NOTIFICATIONS_ALLOW_PRIVATE` | _(unset)_ | Set to `1` to flip outbound webhook SSRF policy from Strict to LAN, allowing RFC1918 targets. Use when ntfy / Home Assistant / Gotify live on your private network. Loopback, link-local, and cloud-metadata endpoints stay blocked. |
| `BINDERY_ALLOW_LINK_LOCAL_SERVICES` | _(unset)_ | Set to `1` or `true` to let the URLs you type for your own services use link-local addresses (`169.254/16`, `fe80::/10`): indexers, Prowlarr, download clients, Audiobookshelf, Grimmory and the Calibre plugin. Off by default. Needed on rootless Podman with pasta networking, where the host is only reachable from a container at `169.254.1.2`. Cloud metadata addresses (`169.254.169.254`, `169.254.170.2`, `fd00:ec2::254`) stay blocked even when this is on, and so does link-local for indexer-provided download links, cover images and webhooks. See [Service URLs and the SSRF policy](#service-urls-and-the-ssrf-policy). |
| `BINDERY_DOWNLOAD_ALLOW_LOOPBACK` | _(unset)_ | Set to `1` to allow Bindery to fetch indexer-provided `.torrent` / `.nzb` download links that resolve to **loopback** (`127.0.0.1`, `::1`). Off by default because the download URL is chosen by the indexer's response (not an admin-typed value), so a malicious indexer could otherwise point it at a service on Bindery's own loopback. Turn this on when you legitimately run Prowlarr / an indexer co-located on loopback (e.g. `network_mode: host` with the companion bound only to `127.0.0.1`, [#1062](https://github.com/vavallee/bindery/discussions/1062)). RFC1918 LAN targets are allowed regardless; link-local and cloud-metadata stay blocked. |
| `BINDERY_ALLOW_LAN_OIDC` | _(unset)_ | Set to `1`/`true` to disable the SSRF guard on the OIDC discovery probe. A private (RFC1918) issuer works without it; it is only needed for a loopback, link-local or cloud-metadata address, in practice a provider running on the Bindery host. See [auth-oidc.md](auth-oidc.md). |
| `BINDERY_OUTBOUND_PROXY` | _(empty)_ | Route Bindery's **remote-facing** outbound HTTP through a proxy: indexer searches, metadata/cover providers, webhook notifications, and the telemetry ping. A single URL whose scheme selects the protocol — `http`, `https`, or `socks5` (e.g. `http://proxy.lan:3128`, `http://user:pass@proxy:3128`, `socks5://gluetun:1080`). Credentials go in the URL userinfo and are never logged. Download clients and OIDC discovery are intentionally left direct. Handy for routing egress through a VPN container's proxy (e.g. the Privoxy on `:8118` in binhex's `*vpn` images). |
| `BINDERY_OUTBOUND_PROXY_BYPASS_LOCAL` | `true` | When the proxy is set, dial LAN / loopback destinations **direct** instead of through it: any RFC1918 / loopback / link-local IP, `localhost`, `*.local` / `*.lan` / `*.internal`, and single-label Docker service names (e.g. `prowlarr`, `jackett`). Keeps a local indexer manager reachable while remote egress still flows through the proxy. Set `false` to force every in-scope request through the proxy. |
| `BINDERY_OUTBOUND_PROXY_NO_PROXY` | _(empty)_ | Comma-separated extra exceptions that always bypass the proxy, on top of `BINDERY_OUTBOUND_PROXY_BYPASS_LOCAL`. Each entry is a host, a domain suffix (`example.com` also matches `sub.example.com`), or a CIDR (`10.0.0.0/8`). Use for a Prowlarr / Jackett reached by a dotted, public-looking hostname (e.g. a `*.ts.net` Tailscale name) that the local-bypass heuristics won't catch. |
| `BINDERY_CONTACT` | _(falls back to project URL)_ | Contact pointer Bindery advertises in its `User-Agent` header. Accepts a `mailto:` URI, a bare email address (auto-prefixed with `mailto:`), or an `http(s)://` URL. **Set this when OpenLibrary author/title searches return HTTP 403** — OpenLibrary rate-limits per-UA and the default shared URL causes the whole Bindery fleet to count as one client. A per-instance contact differentiates each install and satisfies OpenLibrary's API policy (see [#848](https://github.com/vavallee/bindery/issues/848)). Example: `BINDERY_CONTACT=you@example.org`. Bindery never connects to the address; it goes only into the header. |
| `BINDERY_RATE_LIMIT_MAX_FAILURES` | `5` | Maximum failed password attempts per account at one address within the rate-limit window, for the login page and OPDS Basic auth (IPv6 addresses are grouped by /64). Attempts are also limited to 4x this value per address across all accounts. A successful login clears only its own account at that address. An attempt counts as soon as it is checked, so simultaneous attempts cannot exceed the limit. |
| `BINDERY_RATE_LIMIT_WINDOW_MINUTES` | `15` | Duration in minutes of the login rate-limit window, shared by both limits described under `BINDERY_RATE_LIMIT_MAX_FAILURES`. Each failure stops counting once it is older than the window. |
| `BINDERY_SHUTDOWN_GRACE` | `10s` | How long to drain in-flight HTTP requests after receiving SIGTERM or SIGINT before moving on to the background-job drain. Accepts a Go duration (e.g. `30s`, `2m`); a bare number is rejected and the default is kept. Increase if your load balancer / Kubernetes sends long-lived SSE or WebSocket connections. |
| `BINDERY_JOBS_DRAIN_GRACE` | `15s` | How long to drain detached background jobs (ABS import, Grimmory sync, manual library scan, startup syncs) after the HTTP server has stopped and before the database is closed. These jobs are cancelled at drain start and given this window to wind down cleanly; any still running when it expires are logged and the process proceeds to shut down. Accepts a Go duration (e.g. `45s`, `2m`). This grace runs **after** `BINDERY_SHUTDOWN_GRACE`, so the two sum to the total shutdown budget: the defaults total 25s, under Kubernetes' default 30s `terminationGracePeriodSeconds`. If you raise either, raise `terminationGracePeriodSeconds` to match so drains finish before SIGKILL. The bundled Helm chart sets `terminationGracePeriodSeconds: 30` in its Deployment template with no values key, so raising the graces past 25s in total means patching that template. |
| `BINDERY_ENFORCE_TENANCY` | _(off)_ | Set to `true`/`1` to enforce per-user data isolation: each user sees only their own authors and books (quality and metadata profiles and root folders stay shared and admin managed), and the join-scoped queue / history / pending / OPDS feeds are scoped to the requesting user. **Defaults off**, in which case every authenticated user shares one library view (single-user behaviour). Admin-only configuration gating applies regardless of this flag. Accepted truthy values are `1`, `true`, `yes` and `on`. When more than one user account exists and the gate is off, Bindery logs one warning at startup naming the variable, because those accounts share a single library view. See [multi-user.md](multi-user.md). |
| `BINDERY_LOG_RETENTION_DAYS` | `14` | Days to retain persisted log entries in the SQLite log store before they are pruned. The same value is editable at **Settings → Logs → Log Retention**. |
| `BINDERY_IMAGE_CACHE_MAX_MB` | `2048` | Ceiling, in megabytes, on the proxied cover cache (`image-cache/` under `BINDERY_DATA_DIR`). The cache sits on the same volume as the database, so this keeps it from growing until that volume is full. Once the cache reaches the ceiling, covers are still fetched and shown, they are just not stored until a sweep frees room. The sweep runs about a minute after startup, once a day after that, and within the hour (at most once an hour) when a cover could not be stored. It removes entries past their 30 day age limit, then, if the cache is still above nine tenths of the ceiling, the oldest entries until it is not. Size is counted the way the disk sees it: every cached file is rounded up to 4 KiB, and each cover is two files, so a cover counts for at least 8 KiB. The default is far more than a large library uses, so most installs never reach it. A value that is not a positive whole number keeps the default, and anything above `1048576` (1 TiB) is treated as that. `GET /api/v1/system/status` reports the current size as `imageCacheBytes` and the ceiling as `imageCacheMaxBytes`. |
| `BINDERY_DOWNLOAD_RETENTION_DAYS` | `90` | Days to keep a finished download row before the scheduler deletes it. `0` keeps every row, which is how Bindery behaved before this setting existed. Only `imported` and `failed` rows are trimmed, counted from when they finished (the import time, or the moment of failure). Queued, downloading, importing, `importFailed`, `importBlocked`, `importExternal` and `importHeld` rows are never trimmed, nor is an `imported` or `failed` row while a newer row still names the same torrent or usenet job in a download client. History, the blocklist and your library are not touched. The job runs every 6 hours, the first pass six hours after startup, and deletes in small batches so it does not hold up requests. **What this changes:** `downloads.guid` is unique, and an imported row whose book still exists is what makes a grab of that same release answer "already imported". Once the row is trimmed that release can be grabbed again, which only comes up when the book becomes wanted again (for example you deleted its file) and the same release is the best match. Set `0` if you rely on that refusal for old imports. The first pass after an upgrade removes every row already past the window in one go, which on a long running install is most of the table, so set this to `0` in the environment before the first start of the new version if you want to keep them. The Queue page separately stops listing an `imported` row after 7 days (see `docs/API.md`), whatever this is set to. |
| `BINDERY_TRUSTED_PROXY` | _(empty)_ | Comma-separated IP/CIDR list of reverse proxies trusted to set `X-Forwarded-*`. Used for two things: (1) resolving the real client IP (for local-only auth and the per-IP login rate-limiter) by walking the `X-Forwarded-For` chain and only trusting hops in this list — never a client-supplied leftmost entry; and (2) honouring `X-Forwarded-Proto` / `X-Forwarded-Host` for the public scheme/host, which drives the fully-qualified OPDS feed link URLs, the `BINDERY_COOKIE_SECURE=auto` decision, and the OIDC `redirect_uri`. Requests from any peer **not** in this list have all `X-Forwarded-*` stripped, so behind a TLS-terminating proxy (Traefik / Caddy / nginx) those links fall back to `http://` until the proxy's IP/CIDR is listed here — **set it even if you are not using proxy auth.** An entry like `0.0.0.0/0` trusts every peer and effectively disables per-IP decisions. **Required** when proxy auth mode is active — Bindery refuses to start without it. **It also matters for `local-only` auth mode:** local-only serves any client whose resolved IP is private, and with this list empty that decision falls back to the TCP peer. Behind a reverse proxy the peer is the proxy's own private address, so every proxied request qualifies as local. Set it whenever Bindery is reached through a proxy, or use `enabled` mode instead; Bindery logs a warning at startup and on a mode change when it sees local-only with this unset. The client address is read from `X-Forwarded-For` first, then `True-Client-IP`, then `X-Real-IP`, so a proxy that sets only `X-Real-IP` is understood too. When a request from a private-range address carries forwarded headers but that address is not in this list, Bindery logs one warning (`forwarded headers from a private-range peer were ignored…`) and otherwise behaves as before. |
| `BINDERY_ALLOWED_HOSTS` | _(empty)_ | Only matters in `local-only` and `disabled` auth mode. Comma separated host names that may use those modes without a login, on top of the ones always accepted (IP addresses, `localhost` and `.localhost`, single label names, `.local`, `.lan`, `.home.arpa`, `.internal`, `.localdomain`, and the host of `BINDERY_OIDC_REDIRECT_BASE_URL`). `*.example.com` matches every name under a domain, needs at least two labels after `*.`, and must never be used for a shared domain such as `duckdns.org` or `ts.net`. A bare `*` switches the check off (DNS rebinding protection off, logged at startup). Set it when you open Bindery by a dotted name such as `books.example.com`, a Tailscale `*.ts.net` name, `nas.fritz.box` or a Kubernetes name like `bindery.media.svc`; otherwise that name gets the login page and `403` naming this variable. The name checked is the `Host` header Bindery receives, plus `X-Forwarded-Host` from a peer in `BINDERY_TRUSTED_PROXY`. Requests with an API key or a session are not checked. See [Host names in local-only and disabled mode](#host-names-in-local-only-and-disabled-mode). |
| `BINDERY_TELEMETRY_DISABLED` | _(unset)_ | Set to `true` to opt out of the daily anonymous telemetry ping before any DB setting exists (e.g. on first boot). Equivalent to `telemetry.enabled: false` in **Settings → Logs**, but takes effect before the first ping fires. |
| `BINDERY_DEPLOY_METHOD` | _(auto-detected)_ | Overrides the deployment method reported in the daily telemetry ping, for cases the auto-detection cannot tell apart. The Helm chart already sets `helm`, so a chart install is not counted as a bare manifest. Ignored entirely when telemetry is off. |
| `BINDERY_DB_FK_CHECK` | _(unset)_ | Offline database integrity tool, for deployments where the container command can't be edited. `report` lists rows whose foreign keys point at a missing parent and exits without changing anything; `repair` cleans them up (see [Database foreign-key integrity](#database-foreign-key-integrity)) and exits. Either value stops Bindery from starting normally — unset it afterwards. Equivalent to the `db-check` / `db-repair --yes` subcommands. |
| `BINDERY_FRAME_ANCESTORS` | _(empty)_ | Allow the UI to be embedded in an `<iframe>` by a dashboard such as Organizr ([#1367](https://github.com/vavallee/bindery/issues/1367)). Empty (the default) blocks all framing (`Content-Security-Policy: frame-ancestors 'none'` + `X-Frame-Options: DENY`). Set it to a CSP `frame-ancestors` source list to opt in — `'self'` for same-origin framing, or a specific origin like `https://organizr.example.com` (space-separate multiple origins). When set, `X-Frame-Options` is dropped so it can't override the allowlist. Only allow origins you trust: framing widens clickjacking exposure. |

## Service URLs and the SSRF policy

Outbound URLs are validated against an SSRF policy. Two trust levels apply:

- **Admin-typed service URLs**: download clients (qBittorrent/Transmission/Deluge/rTorrent/SABnzbd/NZBGet), indexers, Prowlarr, the Audiobookshelf base URL, and the Calibre plugin URL. These **allow loopback** (`127.0.0.1`, `::1`) and RFC1918 LAN ranges (`10/8`, `172.16/12`, `192.168/16`). So `http://127.0.0.1:9696` or `http://localhost:50155` work when the service runs on the same host (including `network_mode: host`, or a companion bound only to loopback). Link-local (`169.254/16`, `fe80::/10`) is blocked unless you set `BINDERY_ALLOW_LINK_LOCAL_SERVICES=1` (see the Podman note below), and cloud-metadata endpoints (`169.254.169.254`, `169.254.170.2`, `fd00:ec2::254`, `metadata.google.internal`) are always blocked. These endpoints are admin-only and CSRF-gated, so loopback is the operator's call.

- **Indexer-provided download links**: the `.torrent` / `.nzb` URL Bindery fetches from a search result. This is data chosen by the indexer's response rather than an admin-typed value, so it keeps the stricter posture: RFC1918 LAN targets are allowed, but **loopback is blocked** unless you set `BINDERY_DOWNLOAD_ALLOW_LOOPBACK=true`. That is the gotcha when Prowlarr runs on `localhost`. Configuring the indexer succeeds (admin-typed URL), but the download link it returns also points at loopback and is rejected at fetch time. Set the env var, or reach Prowlarr by a LAN IP / Docker gateway / service name so the returned links are RFC1918. Link-local and cloud-metadata stay blocked either way, `BINDERY_ALLOW_LINK_LOCAL_SERVICES` included.

- **Untrusted / outbound URLs** — proxied cover images (URLs that come from metadata providers and book data) and outbound notification webhooks. These keep blocking loopback, link-local, and cloud-metadata, plus the shared address space `100.64.0.0/10` (CGNAT, Tailscale), `198.18.0.0/15`, `192.0.0.0/24`, and NAT64 (`64:ff9b::/96`) and 6to4 (`2002::/16`) addresses that embed a blocked IPv4 address. Webhooks additionally block RFC1918 unless `BINDERY_NOTIFICATIONS_ALLOW_PRIVATE=true`. Covers from an imported Calibre library never go through this policy: the import copies each `cover.jpg` into `covers/` under `BINDERY_DATA_DIR` and the image endpoint serves that copy, so no cover server on the LAN and no exception to the policy is needed (#2564).

If a same-host service still isn't reachable, the usual cause is that the service is bound to an interface your URL doesn't match (for example SABnzbd listening only on `127.0.0.1` while you used the LAN IP, or vice versa). Either point Bindery at the interface the service actually listens on, or set the service to listen on `0.0.0.0`.

**Outbound proxy interaction.** When `BINDERY_OUTBOUND_PROXY` is set, in-scope requests are dialled to the proxy and the proxy resolves the destination, so the destination-URL SSRF validation still runs up front. The per-connection dial re-check (the DNS-rebind guard) can then only see the proxy's own address, not the target's — so for the strict-policy cover-image proxy that re-check is skipped whenever a proxy is configured; otherwise it would reject a LAN/loopback proxy and block every cover fetch. Local destinations skip the proxy entirely per `BINDERY_OUTBOUND_PROXY_BYPASS_LOCAL` (see [Environment variables](#environment-variables)), which is also what keeps a LAN indexer manager (Jackett/Prowlarr) reachable.

**Outbound proxy and direct connections (#1640).** The dial to the proxy itself is exempt from the per-connection re-check, so a LAN or loopback proxy keeps working. A destination that skips the proxy through `BINDERY_OUTBOUND_PROXY_BYPASS_LOCAL` or `BINDERY_OUTBOUND_PROXY_NO_PROXY` is dialled directly, and that direct connection is now checked against the same policy as it would be with no proxy configured; before #1640 it was not. If a destination you bypass is refused with `not allowed: points to ...`, it resolves to an address the policy for that feature blocks, for example loopback for a cover image or a webhook.

**Download client and Audiobookshelf connections.** These are always direct, never through `BINDERY_OUTBOUND_PROXY`. Each connection is checked when it is made against the admin-typed service policy above: loopback, LAN and Docker hostnames work, link-local is refused unless the option is on, and cloud-metadata addresses are always refused. A redirect a service answers with never gets the link-local allowance, only the base URL you typed does. A client saved on a `169.254.x.x` address fails its connection test with `points to link-local address` unless `BINDERY_ALLOW_LINK_LOCAL_SERVICES=1` is set.

**Rootless Podman with pasta (#2036).** With pasta networking the host is exposed to the container at `169.254.1.2` (pasta's `map-guest-addr` option), and Podman can map your reverse-proxy hostnames to it in `/etc/hosts`. The host's own public address is not reachable from inside the container, so a Prowlarr or download client running on the host can only be reached through that link-local address. Set `BINDERY_ALLOW_LINK_LOCAL_SERVICES=1` and use either `169.254.1.2` or a hostname that resolves to it in the service URL. Hostnames are checked by the address they resolve to. Indexers, Prowlarr, download clients and Audiobookshelf check that on every connection. Grimmory and the Calibre plugin only check the URL when you save it, because those clients have no connect time guard. The option only applies to the admin-typed service URLs above. It never opens the cloud metadata addresses, and indexer-provided download links, cover images and webhooks still refuse link-local. A redirect never gets the link-local allowance, even one from your own link-local service back to itself (a trailing slash redirect, an http to https upgrade, a login redirect), so it fails closed with a `redirect blocked` error. Use the final URL, for example the https address, as the base URL so no redirect is needed.

### What goes in a download client's Host field

Host takes a hostname or an IP address and nothing else. The scheme comes from the **Use SSL** checkbox, the port from the **Port** box beside it, and any reverse proxy prefix from **URL Base**. A URL copied out of a browser address bar carries all three, so Bindery rejects it on save rather than storing a value that cannot work (#2203):

| Typed into Host | Rejected because | Enter instead |
|---|---|---|
| `192.168.1.50:8080/#/` | it carries a port and a path | Host `192.168.1.50`, Port `8080` |
| `192.168.1.50:8080` | it carries a port | Host `192.168.1.50`, Port `8080` |
| `192.168.1.50/qbittorrent` | it carries a reverse proxy path | Host `192.168.1.50`, URL Base `/qbittorrent` |
| `admin:secret@192.168.1.50` | it carries credentials | Host `192.168.1.50`, plus the Username and Password fields |

Two inputs are cleaned up rather than rejected, because neither changes where the request goes: a leading `http://` or `https://`, and a single trailing slash.

IPv6 works in either spelling. `::1` and `[::1]` are both accepted and both reach the same address.

### qBittorrent behind a proxy that asks for a login (seedboxes)

Some hosted setups put a reverse proxy in front of qBittorrent that demands HTTP basic auth before a request reaches qBittorrent at all. Without it the connection test fails with `qBittorrent auth failed (HTTP 401): Unauthorized`, because that 401 comes from the proxy and not from qBittorrent (#3693).

Not every seedbox 401 is a proxy login. Up to v1.50.0 Bindery's login also sent `Origin` and `Referer` headers, and qBittorrent's CSRF check compares those with the `Host` it receives. Behind a reverse proxy that is the proxy's upstream address, or the public name without the port, so qBittorrent refused the login with the same `401 Unauthorized` before it checked the username and password, while Sonarr and Radarr, which send neither header, connected fine (#3668). The login no longer sends them. If the 401 persists, a proxy login is the next thing to check, and with no proxy in front it is qBittorrent's own Host header validation (Tools → Options → Web UI). Wrong qBittorrent credentials are reported differently, as "credentials rejected".

Open the qBittorrent client form, expand **Proxy login (optional)** and fill in **Proxy username** and **Proxy password**. Bindery then sends them as an `Authorization: Basic` header on every request to that client (login, status polling, add, delete and the connection test). They are separate from the qBittorrent Username and Password, which are still used for qBittorrent's own login form.

The proxy password is stored like the other client passwords and is never sent back to the browser. Leave it blank when editing to keep the stored one, or empty the proxy username to remove the proxy login. Changing the client type, host, port, TLS setting or URL base clears the saved API key, password and proxy password unless you enter new ones in the same save, so they are never sent to the new address. The header is only sent to the scheme and host you configured, never to a redirect target on another host or from `https` down to `http`, and `user:pass@` in the Host field still does not work. The section only exists for qBittorrent.

### slskd (Soulseek)

Soulseek is opt in. Bindery does nothing with it until you add a slskd client, and it never speaks the Soulseek protocol itself: slskd does, and Bindery talks to slskd's REST API ([#1717](https://github.com/vavallee/bindery/issues/1717)). You can add the client, test it and run Diagnose on it. With it enabled, interactive search also searches Soulseek and you can grab what it finds by hand.

What you need:

- **slskd 0.26.0 or newer.** Bindery uses the batch download endpoint that first appears in 0.26.0, and Diagnose tells you to update when slskd is older.
- **An API key with a write role.** slskd's default API keys are read only. In slskd's settings, create a key with the `readwrite` (or `administrator`) role and put it in the client's API Key field. Diagnose checks the role and says so when the key is read only. Bindery sends the key only in the `X-API-Key` header, never in a URL.
- **slskd logged in to Soulseek.** The slskd Soulseek username and password are set in slskd, not in Bindery.
- **A VPN and a forwarded port.** Peers connect to you to send files. Without a forwarded port most peers cannot reach slskd, and downloads stall or fail. Forward slskd's listen port (50300 by default) on your router, or use slskd's VPN port forwarding. slskd reports a forwarded port only with its VPN integration, so Diagnose cannot detect a router port forward. It shows that row as informational when no port is reported, and it never counts against the client.
- **A path remap if the folders differ.** Set the client's path remap from slskd's downloads folder to the folder Bindery sees, for example `/app/downloads:/media/soulseek`. Diagnose reads slskd's downloads folder and checks it through the remap.

Fill in the client like any other: host, port (slskd listens on 5030 by default), URL base if slskd sits behind a reverse proxy, and the API key. There is no category field because slskd has no categories.

What works today: with a slskd client enabled, the book page's interactive search, the Wanted page search and the free text Search page also ask slskd, and the Soulseek results appear in the same list as your indexer results. Each one carries a Soulseek badge, the peer's user name, how many files it holds, and whether the peer has a free upload slot or how long its queue is. You can grab them. Grabbing is interactive only: the automatic search that runs for wanted books does not use Soulseek at all, and nothing is ever grabbed from Soulseek without you pressing Grab. Auto grab is not included.

What counts as one result: an e-book file is one result, so a peer's author folder holding several books gives one result per book. An audiobook folder is one result named after the folder, and its `CD1`, `Disc 2` and `Part 3` sub folders are part of that book, in disc order. A folder is split into one result per file only on clear evidence from the book you searched for (an mp3 folder named for the author and not the title, or several differently named m4b or m4a files); chapters with their own titles, and files that differ only by a part or disc marker such as `Part One` or `Disc A`, stay one result, while volumes of a series (`Vol 1`, `Vol 2`) stay separate results. An author folder that holds a single book as titled chapters cannot be told from several books, and shows one result per file; a part marker Bindery does not recognise can split the halves of one book the same way. A numbered list of different books in one folder still shows as one result. slskd writes all the files of a grab flat into one folder, so discs that would mix up their files (the same file name, or the same track numbers) are offered one result per disc, with the disc folder in the title, and so is a multi disc book over the 200 file or 10 GiB limit. One peer shows at most 25 results, the best matches for the book you searched for. Bindery decides which side of "Author - Title" is the author from the book you searched for, and leaves author and title blank when the name does not match it.

How a Soulseek grab runs:

- Bindery asks slskd for the files of the folder you picked, from that one peer, in one batch. The files land in slskd's downloads folder under `bindery/<download id>/`. The folder name holds the download's id and nothing else, so no title or user name is written to disk.
- **slskd and Bindery must share the downloads volume**, or the client's path remap must reach slskd's downloads folder. Bindery reads the finished files from `<slskd downloads folder>/bindery/<id>/` through the remap, then imports them like any other download. If it cannot see the folder the download is marked as an import failure that says so, and it is retried for a few checks before it is blocked.
- A download is complete only when every requested file finished. slskd retries a failed transfer itself before it reports it (3 attempts by default, `transfers.download.retry` in slskd's configuration) and shows it as queued in between, so Bindery treats a failed file as final. If any file fails, is rejected by the peer or is cancelled, the whole download is failed with a message, its transfers are cancelled in slskd and the files that did arrive are deleted. Nothing is imported from a half download, and you can pick another result.
- A peer's queue can be long, so waiting is allowed: a download that has been queued or starting for 30 minutes with nothing moving is cancelled in slskd and failed. Change the 30 minutes with the `slskd.queue_stall_minutes` setting under Settings, Advanced (5 to 1440 minutes). It applies to every slskd client. One that is transferring but has received no new bytes for 10 minutes is cancelled and failed the same way. The Queue shows the peer's name and, while queued, the place in its upload queue when slskd reports one.
- Removing a Soulseek download from the Queue cancels its transfers in slskd. With "delete files" ticked it also deletes that download's own folder. Other downloads' folders are never touched. After a successful import the finished transfers are removed from slskd's list and the files stay where they are, in case slskd shares that folder back.
- Bindery never follows a symbolic link inside the download folder, but a hardlink that slskd places there cannot be told apart from an ordinary file, so it is imported like one. A download is limited to 200 files and 10 GiB in total. A folder over either limit is not offered, because a grab of it would be refused.

Files from peers are checked harder than files from an indexer. For a Soulseek download the import check runs in block mode whatever the content check settings say, with one exception: if you have set a content check to off, that stays off. In block mode the import is refused, the release is blocklisted and the book stays wanted when:

- the folder holds the wrong format for what was grabbed, for example audio files for an ebook;
- an EPUB or Kindle file cannot be opened;
- an EPUB or Kindle file says it is a different book (its title and author do not match);
- audiobook tags clearly name another book;
- the file's language is outside the language profile, where the file says what it is.

The blocklist entry is keyed on the Soulseek result itself (the peer and the files), since a Soulseek result has no indexer. A refused download keeps its folder, so Match to book in the Queue or manual import can still bring the files in if you decide they are right.

**PDF has no content check.** Bindery does not read a PDF's inside, so a PDF from Soulseek is only held to the format rule above and always imports if the format matches. Look at the file yourself before you trust a PDF from a stranger.

Soulseek searches are slow next to an indexer. slskd runs one search at a time and Bindery asks it to collect answers for up to 15 seconds, so a search that includes Soulseek usually takes that long to finish. Bindery waits for slskd at most 45 seconds by default, counting any time spent queued behind another search. Change that with the `slskd.search_wait_seconds` setting under Settings, Advanced (5 to 50 seconds). When the wait runs out, Bindery stops the search in slskd, deletes it there, and uses the results peers had already sent, so a slow search still shows what it found. On the book page, the Wanted page and the Search page the indexer results show as soon as they are ready and the Soulseek results are added below them when slskd answers, so a slow slskd no longer delays them. API clients that do not send `sources=defer` still wait for both: a busy slskd delays them by at most that wait, and a hung one by up to the wait plus 13 seconds (stopping the search, waiting up to 3 seconds for slskd to finish it and reading its answer take a few seconds, then the search gives up on slskd). Reverse proxies often cut a request off after 60 seconds (nginx does by default, with a 504), so keep the setting at 45 or less unless you have raised your proxy read timeout; values from 46 to 50 need that longer timeout. If slskd answers nothing in time, the search goes on without Soulseek and the search debug view shows the slskd source as timed out, under Sources. A book that wants both an ebook and an audiobook sends one Soulseek search and splits the answer between the two formats. If slskd is busy or does not answer, the indexer results still show.

Privacy, so you can decide with the facts: when an interactive search runs, the title and the author's last name you are looking for leave your machine as search text on the Soulseek network, where other users can see search terms. Downloading shows your IP address to the peers you download from. Run slskd behind a VPN, and keep it on a network you are comfortable exposing this way.

### Running Bindery behind a VPN (network_mode: service:*)

When Bindery shares a VPN container's network namespace (for example `network_mode: service:gluetun`), all of Bindery's outbound traffic egresses through the VPN. gluetun's killswitch firewall blocks LAN bound traffic by default, so "Test connection" to on LAN services (Audiobookshelf, Calibre, download clients) times out with `Client.Timeout exceeded while awaiting headers`, even though those same services load fine from a browser on the LAN. That contrast is the tell: the browser reaches the service directly because it is on the LAN, but Bindery is inside the VPN namespace and its LAN bound requests are dropped by the killswitch.

The fix is on the gluetun container, not Bindery. Allow the LAN by setting `FIREWALL_OUTBOUND_SUBNETS` to your LAN CIDR:

```yaml
# gluetun service
environment:
  - FIREWALL_OUTBOUND_SUBNETS=192.168.1.0/24
```

Use your actual LAN subnet. If the target services sit on a different subnet than gluetun, list both comma separated. Restart gluetun after changing it.

### Services behind a private certificate authority

Bindery trusts the certificate bundle built into the image and has no option to skip TLS verification. To reach a download client, indexer or Audiobookshelf server whose certificate is signed by your own CA (step-ca, an internal PKI, a homelab root), add that CA to the trust store from outside: mount the CA certificate in PEM form into a directory and point `SSL_CERT_DIR` at it. The built in bundle still loads, so public services keep working and your CA is added on top.

```yaml
services:
  bindery:
    environment:
      - SSL_CERT_DIR=/certs
    volumes:
      - ./step-ca/root_ca.crt:/certs/root_ca.crt:ro
```

On Kubernetes, mount the CA from a ConfigMap or Secret into the same directory and set the same variable. Restart after changing either. Setting `SSL_CERT_FILE` instead replaces the built in bundle entirely, so only use it with a file that also contains the public roots.

## First-run setup

On first launch Bindery bootstraps itself — **no environment variables are required for auth.**

1. A random API key and session-signing secret are generated and stored in the SQLite database. Both are idempotent: generated once, reused on every subsequent boot.
2. The first page load redirects to `/setup`. Create the administrator account (username + password, 8-character minimum). There is no public self-registration once this account exists; additional users are created by an admin on the **Users** page or auto-provisioned via OIDC — see [docs/multi-user.md](multi-user.md).
3. After setup you're signed in automatically. Later visits redirect to `/login` if the session cookie has expired.

**Default auth mode is `enabled`.** Change it in **Settings → General → Security** if you want:

- `local-only` — skip auth for requests from private IPs (`10/8`, `172.16/12`, `192.168/16`, loopback, IPv6 ULA, link-local). Useful for home networks where the risk profile doesn't warrant a login wall.

  **Pick this mode only when clients reach Bindery directly, or set `BINDERY_TRUSTED_PROXY`.** Behind a reverse proxy (Traefik, Caddy, nginx) or a Kubernetes ingress, the connecting peer is the proxy, and its address on the container network is private. Unless `BINDERY_TRUSTED_PROXY` names that proxy so the real client IP can be resolved from `X-Forwarded-For`, every request the proxy forwards is treated as a local client and served without a login. Set `BINDERY_TRUSTED_PROXY` to the proxy's IP or CIDR, or choose `enabled` mode. Bindery logs a warning at startup, and when the mode is changed, if it sees local-only with `BINDERY_TRUSTED_PROXY` unset.
- `proxy` — identity comes from a trusted reverse proxy's header instead of a Bindery login. It refuses to start unless `BINDERY_TRUSTED_PROXY` names the proxy, and it is set with `PUT /api/v1/auth/mode` rather than the Settings dropdown, which offers only the other three. See [auth-proxy.md](auth-proxy.md).
- `disabled` — no auth at all. Only safe behind a trusted reverse proxy that handles authentication upstream.

  Every request acts as the administrator, so the admin screens and admin API routes answer to anyone who can reach Bindery. A request with no session is attributed to the first admin account; a browser still holding a session from before authentication was turned off keeps that account's own id, so what it adds is owned by that account, but it gets the admin role like everyone else. Browser changes still need the page's own request header, which a cross site form cannot send.

  That includes reading the API key from Settings, adding admin accounts and resetting passwords, and all of it stays in place after you turn authentication back on. If anyone else could reach Bindery while it was off, regenerate the API key and check the Users page once authentication is back.

If you use the `requester` role, pick `enabled` or `proxy`. In `disabled` and `local-only` mode a signed-out browser is served as the administrator, so a requester can step out of the role by signing out.

### Host names in local-only and disabled mode

These two modes admit a browser without a login, so Bindery also checks the host name each request was sent to. Without that, a web page on any site could point its own DNS name at Bindery's LAN address (DNS rebinding) and drive Bindery through a visitor's browser as the administrator, API key included. Requests that carry a session cookie or the API key are not checked, since such a page cannot get either.

**What is checked.** The `Host` header Bindery receives, and, when the connecting peer is listed in `BINDERY_TRUSTED_PROXY`, every name in `X-Forwarded-Host` as well. Ports are ignored and case does not matter. Behind a reverse proxy that is not always the name the browser used: a proxy that rewrites `Host` to its upstream and sends no `X-Forwarded-Host` (nginx's default `proxy_pass` does this, sending something like `bindery:8787`) hands Bindery a name that passes. In that setup the proxy itself decides which names reach Bindery, so make sure it only routes the names you use rather than serving Bindery as a catch all default site, or forward the original name with `proxy_set_header Host $host` or `X-Forwarded-Host`.

**Always accepted:**

- IP addresses, v4 and v6
- `localhost` and names under `.localhost`
- single label names such as `bindery` or `nas`
- names under `.local`, `.lan`, `.home.arpa`, `.internal` and `.localdomain`
- the host of `BINDERY_OIDC_REDIRECT_BASE_URL`

**Everything else needs `BINDERY_ALLOWED_HOSTS`.** That includes the obvious public names such as `books.example.com` behind a proxy or split DNS, and some local looking ones too: Tailscale MagicDNS names (`nas.tailnet-name.ts.net`), FRITZ!Box names (`nas.fritz.box`) and Kubernetes service names with a namespace (`bindery.media.svc` or `bindery.media.svc.cluster.local`). List the exact names, comma separated, or use `*.example.com` for every name under a domain you control (it does not match `example.com` itself). A wildcard needs at least two labels after `*.`, so `*.com` is ignored with a startup warning. Bindery cannot tell a shared domain from your own, so never wildcard a domain other people also get names under, such as `*.duckdns.org` or `*.ts.net`: that would admit every other customer's site. List your exact name instead.

**Opting out.** `BINDERY_ALLOWED_HOSTS=*` switches the check off and Bindery logs a warning at startup saying DNS rebinding protection is off. Only do this when nothing that runs a browser on your network can be pointed at Bindery by a web page, which in practice means almost never; listing your names is the safer fix.

**When a name is refused**, the browser gets the login page with a notice naming the refused host and this variable, API calls without a key get `403` with an error naming it, OPDS readers get the usual Basic challenge, and Bindery logs a warning with the refused name (once per name per hour). Signing in, or sending the API key, works under any name.

## Database foreign-key integrity

Bindery ships two offline subcommands that operate on the database **without running migrations**, so they work on an instance that cannot start:

```bash
bindery db-check              # list rows whose foreign key points at a missing parent
bindery db-repair --yes       # clean them up (back up the database first)
```

Both take an optional path argument and otherwise use `BINDERY_DB_PATH`. On Docker, run them against the stopped container's volume:

```bash
docker run --rm -v bindery-config:/config ghcr.io/vavallee/bindery:latest db-check
docker run --rm -v bindery-config:/config ghcr.io/vavallee/bindery:latest db-repair --yes
```

If your platform doesn't let you change the container command (some NAS app UIs), set `BINDERY_DB_FK_CHECK=report` or `BINDERY_DB_FK_CHECK=repair` instead, start the container once, read the log, then unset the variable.

**Checking from the web UI.** Settings, Storage has a "Check database" button (admin only) that counts the orphan rows per relationship and shows what the schema says should have happened to them. It is read only and runs only when you press it, because it reads the whole database. The check runs on its own read only connection, so Bindery keeps answering while it runs.

**Cleaning up from the web UI.** When the check finds orphan rows, "Preview cleanup" lists, per relationship, what a cleanup would do: delete the rows (`ON DELETE CASCADE`), clear the reference and keep the rows (`ON DELETE SET NULL`), or leave them alone (anything else). Nothing changes until you press the confirm button, and the confirmation is tied to the preview you were shown: if the data changed in between, or the preview is older than 15 minutes, it is refused and you preview again. Then:

1. Bindery saves a backup of the database in the `backups` folder under `BINDERY_DATA_DIR` (the same snapshot Settings, Logs, Backup & Restore takes, named `..._pre-fk-cleanup.db`) and shows you the path. If the backup cannot be made, nothing is changed.
2. It resolves the rows exactly as `db-repair` does. Deleting a row also deletes whatever hangs off it through its own cascades, as the original delete would have, so the row counts shown can be lower than what is removed.
3. It checks the database again and shows what is left. Rows the schema has no safe rule for stay, and are listed. So do rows the database refuses to repair (for example a reference that clearing would leave empty in a column that must have a value): they are skipped with a note and the rest of the cleanup carries on. The preview already leaves out rows it can tell a cleanup will not repair (a table it cannot address by row, a reference in a column that must have a value), but it cannot cheaply tell when another table restricts the delete, so it can still overstate in that case; the result then lists those rows as skipped. A schema with triggers that abort the whole transaction (`RAISE(ROLLBACK)`) is not supported by the cleanup.

Only one check, preview or cleanup runs at a time. The cleanup is admin only and is written to the log as `audit: database drift cleanup started` and `finished`, with who ran it, the counts and the backup file.

How much it disturbs a running instance: the cleanup writes in transactions of 500 rows and lets the rest of Bindery use the database between them; the scans and the backup run on their own read only connections. On a synthetic database with 5,000,000 orphan rows (a 700 MB file, far beyond any real instance) the whole cleanup took about 200 seconds, of which the preview took about 22 seconds, the backup about 5 seconds and the repair the rest. Over those 200 seconds Bindery answered a status request every 100 ms with a median of 9 ms and a worst case of 350 ms. Expect the work to be proportional: a database with a few thousand orphan rows finishes in a moment. Two things to know on very large databases. The cleanup is not all or nothing: each batch is, but if you close the page, a proxy in front of Bindery times the request out, or the 15 minute limit is reached, the batches already done stay and the rest are skipped; run it again to carry on, because every row is checked to still be an orphan before it is touched, and the backup from the first run is still there. And while the repair runs, SQLite cannot trim its write ahead log (`bindery.db-wal`) because the scan that feeds it is still reading, so the log grew to about 1.5 GB in that test. SQLite reuses that space but does not normally give it back until Bindery restarts, so budget the disk space on a database that large.

The command line is still there, and is the way to go when Bindery will not start: preview the rows with `db-check`, then clean up with `db-repair` and the yes flag (it refuses to run without it). Unlike the button, `db-repair` does not take a backup.

`db-repair` is not a blanket delete. Each orphan row is resolved the way the schema says it should have been when its parent disappeared: `ON DELETE CASCADE` rows are removed, `ON DELETE SET NULL` references are cleared (so download history survives with an empty book reference), and anything the schema doesn't cover is left alone and reported. **Take a backup first** — `db-repair` refuses to run without `--yes` for that reason.

Where the orphans come from: before [#1727](https://github.com/vavallee/bindery/issues/1727), foreign key enforcement could silently switch off on a replacement pooled connection, so declared cascades stopped firing. Long-running instances accumulated orphan rows. They are harmless to normal operation — Bindery starts and runs fine with them — and this tooling exists to clean them up on your schedule. See [Troubleshooting](Troubleshooting-Wiki.md#bindery-will-not-start-after-upgrading-foreign_key_check-found-n-violations).

## Database durability

Bindery runs SQLite in WAL mode with `synchronous=NORMAL`. That is the setting SQLite documents as the correct companion to WAL, and it is what the database has used since [#2142](https://github.com/vavallee/bindery/issues/2142).

What it means in practice:

- **An application crash loses nothing.** If Bindery is killed, panics, or the container is stopped, WAL recovery replays the log on next start and every committed transaction is intact.
- **A sudden power loss or OS crash can lose the last few committed transactions**, specifically those not yet checkpointed. It cannot corrupt the database.

Under the previous default (`synchronous=FULL`) every single commit was flushed to disk. Bindery commits constantly on paths nobody triggers by hand: the importer updates status per file, the scheduler polls download clients and writes results back, library scans reconcile rows, and history rows are appended. Paying a disk flush for each of those cost far more than the few seconds of status updates at risk from a power cut.

If your instance runs somewhere with unreliable power and you would rather have the old behaviour, run it on a UPS, or open an issue and it can be made configurable. There is no environment variable for it today because no one has needed one.

This has no bearing on backups. Bindery can take them on a schedule (see [Scheduled backups](#scheduled-backups)), or take a copy of `bindery.db` yourself with the instance stopped or via `sqlite3 bindery.db ".backup"`.

## Upgrading

### What a release asks of you

An upgrade needs nothing from you first. Many installs update on their own (Watchtower, a floating tag, Argo CD), so a release is written to work when nobody has read its notes:

- Migrations apply on their own at startup, after the automatic backup described below.
- New behaviour that needs a choice ships turned off.
- A removed or renamed environment variable or setting keeps working, with a warning in the log, for at least one release.
- If a release cannot meet this, the change is called out in its pull request and listed first in the release notes, and Bindery does not damage data when the step has not been done.

### What to look for in the log

Migrations run once, at startup, so after an automatic container update the log (`docker logs`, `kubectl logs`) says what happened to the database.

| Message | Meaning |
|---------|---------|
| `starting bindery` | The version that is starting (`version`) and the database path. |
| `database ready` | The start succeeded. `schema_version` is the schema now; `previous_schema_version` appears only when this start changed it, and `new_database` only when it created the file. A normal restart logs this line and no migration lines. |
| `database migrations pending` | How many migrations are about to run, `from_version` and `to_version`. It is followed by `backing up the database before migrating` and `backup before migrating written` (`path`, `size`, `duration_ms`), or, when `BINDERY_PRE_MIGRATION_BACKUP` is off, by a warning that no backup is taken, naming the backup folder. A start whose database has not been written since a backup for these migrations logs `a backup from schema version N already exists, not writing another`. If the backup cannot be written, `backup before migrating failed, no migration was applied` gives the folder, the error and the free space, and the start stops before any migration runs. |
| `applied migration` | One per migration, with its file name and `duration_ms`. |
| `database migrations finished` | All of them applied. |
| `database migration failed` | Which one (`version`, `file`), the `error`, and `what_to_do`. Each migration is a transaction, so the failed one is rolled back, but any applied before it stay. |

If an older Bindery is started on a database a newer one has migrated, it exits with `failed to open database` and an error containing `run migrations: schema_migrations contains version`. A build that includes this change goes on to say the database was written by a newer Bindery and how to recover. Older builds (v1.52.0 and earlier, for example) print only the first part, followed by `neither a valid migration filename number nor a valid legacy index`, where the version shown is just the first one their check trips on. In both cases the database is not damaged. Start the newer version again, or restore a backup taken before the upgrade: stop Bindery, copy the backup to `<database path>.restore-pending` (for example `/config/bindery.db.restore-pending`) and start the older version, which swaps it in. That works from v1.33.4. Anything saved after the backup is lost.

Backups log `backup started`, then `backup created` (path, `size` in bytes, `duration_ms`) or `backup failed`. Scheduled rotation logs `old scheduled backup removed`, deleting one by hand logs `backup deleted`, and a restore logs `database restore staged` and, on the next start, `applied pending database restore`. Why a scheduled run did nothing (off, or not due yet) is logged only with `BINDERY_LOG_LEVEL=debug`.

### Automatic backup before migrating

When Bindery starts on an existing database and one or more migrations are waiting, it writes a backup first and only then applies them. This is for installs that update themselves (Watchtower and similar), where nobody takes the backup the upgrade notes ask for. A new database, and a restart with nothing to apply, take no backup and log nothing extra.

- **Where.** In the same backups folder as the others (`/config/backups` in the container image), named `bindery_<date>_<time>__premigration_from_<N>_to_<M>.db`, where `<N>` is the schema version the database was at and `<M>` the newest migration that start was about to apply. The backup is taken after the small idempotent repairs that some older databases need on every start, so `<N>` is the version after those repairs. It is written the same way as the Settings backup button, so it lists under **Settings, Logs, Backup & Restore** and restores from there like any other (see the rollback notes below).
- **One per upgrade, unless the database was written since.** A backup stands in for a new one only when nothing has written to the database file (or its `-wal` file) since the backup was written, the backup was made for the same migrations and is under 24 hours old. That is the restart after a first migration failed and rolled back: the database is as it was, so the first file is still the rollback point. Anything that writes in between means the next start takes its own copy. That includes a start after a partial apply (some migrations applied, a later one failed), and a rollback: if you restored the backup, ran the older version and upgraded again, the rows saved in between are in the new backup. The test goes by file modification times, so it can be wrong where those are unreliable: a system clock set backwards, a filesystem with coarse timestamps (FAT and exFAT keep 2 seconds), or a backups folder on a network share whose server clock differs from this machine's. In those cases an old backup can look newer than the database and no new one is written. If you roll back and upgrade again on such a setup, take a manual backup first. A backup that is not a database (under one page, failing `quick_check`, or with no `schema_migrations`) never counts. A folder that cannot be written does not stop a start that needs no new backup.
- **How many.** The newest 3 are kept, ranked by the schema version they came from, and older ones of this kind are deleted. The oldest one made for the same newest migration is always kept as well, so a start that keeps failing after a partial apply, and writes a copy each time, cannot push out the copy from before the upgrade. A file of this kind that is not a database is not counted and not deleted. This is separate from scheduled backups: their number to keep does not count these files and does not delete them, and this rule never deletes a scheduled or manual backup.
- **Disk space.** Each one is a full copy of the database. Allow room for 3 extra copies, and for a 4th while the oldest is being removed right after the new one is written. If there is not enough room, or the folder cannot be written, Bindery stops, the log and the error name the folder and say why, and no migration is applied, so the schema version is unchanged.
- **A damaged database.** Before it writes the backup Bindery runs `PRAGMA quick_check` on the database. A file that reports damage is not migrated and no backup is attempted: the start stops with an error that says the database may be damaged and that no migration was attempted. The same error appears when the copy itself fails with `database disk image is malformed` or `file is not a database`. Stop Bindery, keep a copy of the file, and restore the newest good backup from the backups folder, or run `sqlite3 <copy> "PRAGMA integrity_check"` on a copy before upgrading. The check reads the whole file, so it adds a few seconds per gigabyte to a start that has migrations waiting; a start with nothing to apply does not run it.
- **Continuing without it.** Set `BINDERY_PRE_MIGRATION_BACKUP=off` (also `false`, `0`, `no` or `disabled`) and start again. Migrations then run with no backup and no database check, and the log says so. Unset or any other value means on. Use it for a full disk or an unwritable backups folder you cannot fix right now, not to get past a damaged database: migrating a damaged file with no rollback point is the one case where it does harm.

### Upgrading to v1.58.0

Take a backup first (see [Backup before upgrade](#backup-before-upgrade)). The release adds one schema migration, applied once at startup:

- **Migration 149** creates the `merged_books` table, which remembers the provider ids of a book that was merged into another by hand (#1358) so a refresh does not create it again. It only adds a table and two indexes and copies no data, so it runs in milliseconds whatever the size of the library.

**Rolling back.** The `Down` section of the migration file is never run, and v1.57.0 refuses to start on the upgraded database because `schema_migrations` lists a version it does not know. The error starts `schema_migrations contains version`. The database is not damaged. To roll back, stop Bindery, restore the backup you took before upgrading and start v1.57.0. If the upgrade ran with the automatic backup on, that is the newest `__premigration_from_148_to_149` file in the backups folder. Anything saved after the upgrade is lost with it.

### Upgrading to v1.57.0

Take a backup first (see [Backup before upgrade](#backup-before-upgrade)). The release adds two schema migrations, applied once at startup:

- **Migration 146** adds the `skip_fractional_series_positions` column to metadata profiles (#4453), off for every existing profile, so nothing changes until you turn the setting on.
- **Migration 147** rebuilds the `requests` table so a request can be a book removal (`kind = 'book_removal'`, #4472). Every existing request is copied with its id, and the next request id continues from where it was. A request left pointing at a user, book or author that no longer exists (possible only on databases that ran for a while with foreign keys off) is cleaned up the way the foreign keys would have done it: the dangling reference is cleared, and a request whose owner is gone is dropped. The table gains `created_book`, which records that approving a book request inserted the book. It is 0 for every request approved before the upgrade, so with `requests.removal_self_service` on, books requested before the upgrade still wait for an admin when their requester asks for them to be removed. The migration also creates `request_auto_approvals`, a log of approvals that ran without an admin, which the daily auto approve allowance now counts from. Every past approval with no deciding admin (`decided_by` NULL) is copied into it, so the upgrade does not reset anyone's allowance. That includes approvals an admin made with the API key, or under an auth mode with no user id, because the old rows cannot tell those apart from automatic ones. Such approvals made on the day of the upgrade count against the requester's allowance until midnight UTC, as they did before the upgrade. Approvals made after the upgrade are logged only when they really were automatic. Only rows from the current UTC day are counted, and rows older than 48 hours are pruned at the next approval, so the old ones have no effect.

Nothing changes until an admin turns on one of the two new settings, which are off: requesters gain an **Ask to remove** action, and those requests wait in the queue like any other.

**Rolling back.** The `Down` sections of the migration files are never run, and v1.56.0 refuses to start on the upgraded database because `schema_migrations` lists a version it does not know. The error starts `schema_migrations contains version`. The database is not damaged. To roll back, stop Bindery, restore the backup you took before upgrading and start v1.56.0. If the upgrade ran with the automatic backup on, that is the newest `__premigration_from_` file in the backups folder; the new version writes one before it migrates (named `..._from_145_to_147.db` for a database upgraded from v1.56.0). Anything saved after the upgrade is lost with it, removal requests included.

### Upgrading to v1.56.0

Take a backup first (see [Backup before upgrade](#backup-before-upgrade)). The release adds two schema migrations, both applied once at startup:

- **Migration 144** creates the `import_item_progress` table, which a BookOrbit import uses to resume.
- **Migration 145** adds `requests.language` (default empty), the language a book request can name.

Two import routes changed. `POST /api/v1/migrate/goodreads/preview` and `POST /api/v1/migrate/csv` now answer 202 at once and run in the background. Read the result with `GET` on the same path. A script that read the result from the `POST` needs updating.

**Rolling back.** v1.55.0 does not start on the upgraded database. To go back, stop Bindery, restore the backup you took before upgrading and start v1.55.0. Anything saved after the upgrade is lost with it.

### Upgrading to v1.55.0

Take a backup first. The release adds two schema migrations, both applied once at startup:

- **Migration 142** adds `downloads.handed_off_at`, a nullable column that records when a download was handed to an external tool.
- **Migration 143** creates the `notification_deliveries` table behind the webhook delivery log.

Webhooks are now sent in the background and retried. A target can get an event late, out of order after a failure, or twice if Bindery stops in the middle of a send.

**Rolling back.** v1.54.1 refuses to start on the upgraded database, with an error that starts `schema_migrations contains version`. The database is not damaged. To go back, stop Bindery, restore the backup you took before upgrading and start v1.54.1.

### Upgrading to v1.52.0

Take a backup first (see [Backup before upgrade](#backup-before-upgrade)). The release adds three schema migrations, all applied once at startup:

- **Migration 131** adds `users.requests_auto_approve_override`, a nullable column, and copies each account's old `requests_auto_approve` value into it as an explicit 0 or 1. Every existing account keeps what it had (on becomes **Always**, off becomes **Never**); only accounts created afterwards start unset and follow `requests.auto_approve_default`. The old column is left in place and is no longer read or written.
- **Migration 132** adds `downloads.import_manual` (default 0), which records whether a download held by drop folder pair gating was a manual import. Rows held before the upgrade read 0.
- **Migration 133** repoints Audiobookshelf edition provenance (`abs_provenance.local_id` for `edition` rows) at the edition named by its foreign id, repairing rows an earlier bug could point at the wrong edition. Rows that are already right, or whose edition no longer exists, are left alone, and it is safe to run again.

**Rolling back.** The `Down` sections of the migration files are never run, and v1.51.1 refuses to start on the upgraded database because `schema_migrations` lists versions it does not know. The error starts `schema_migrations contains version`. The database is not damaged. To roll back, stop Bindery, restore the backup you took before upgrading and start v1.51.1. Anything saved after the upgrade is lost with it.

### Legacy migration-marker repair

Some databases written by an older positional migration runner can report every
migration as applied while missing `books.excluded`. On startup, Bindery now
checks the live schema and restores that additive column automatically. Take a
normal SQLite backup before upgrading; no manual SQL is required for this
specific repair.

### Duplicate key recompute (v1.42.0)

The key Bindery stores in `books.dedup_key` to recognise the same book twice now
folds a title filed with its article last (`Trace of Death, A` and `A Trace of
Death`, #3122), so it is rewritten for every book once, on the first start after
the upgrade. It runs during startup, before Bindery begins serving, and adds no schema
migration; on a development machine 100,000 books took about 1.4 seconds. Rows that now share a key are neither merged nor removed: they
show up together in **Review duplicates** for you to decide.

### Startup work and background changes in v1.42.0

- **Migration 107** adds four indexes (History by event type, pending releases per book, the newest-first downloads list and the quality profile in-use check). They are built once at startup, about half a second on a database with 200,000 history rows.
- **Finished download rows are trimmed.** The first pass of the retention job runs about six hours after the first start of the new version and deletes every `imported` or `failed` row older than `BINDERY_DOWNLOAD_RETENTION_DAYS` (default 90) in batches. On a long running install that is most of the table. Set the variable to `0` before that first start to keep the rows. See the variable's row in the environment table.
- **Log lines are written in batches** of up to 100 records or 250 ms. After a crash or power loss the newest 250 ms of log rows can be missing from Settings, Logs; a normal shutdown writes everything.

### Calibre library covers repair

Versions before the #2564 fix stored each Calibre-imported book's cover as the library's absolute path in `editions.image_url`, which nothing could serve. On every start Bindery now runs a background pass over such rows: each readable `cover.jpg` is copied into `covers/` under `BINDERY_DATA_DIR` and the edition (and the book, when it has no provider cover) is repointed at the copy. No schema migration is involved. The Calibre library must be mounted at the path recorded in the rows for the pass to read the files; rows it cannot read are left untouched and retried on the next start, and a library import rewrites them as well. Progress is logged as `calibre cover repair finished` at `info`.

### ABS import deployment note

**Schema:** ABS import uses migrations `029` through `033`. They create five ABS tables: `abs_import_runs`, `abs_provenance`, `abs_metadata_conflicts`, `abs_import_run_entities`, and `abs_review_queue`. Migration `031` also adds `dry_run`, `source_config_json`, and `checkpoint_json` to `abs_import_runs`; migration `033` is currently a no-op compatibility migration. Take a normal SQLite backup before upgrading, then let Bindery apply the migrations on startup.

**Outbound ABS requests:** ABS probes and imports send `User-Agent: bindery/<version>` to the configured ABS server. Development or unversioned builds use `bindery/dev`.

### Metadata request caching

Author and book searches through the metadata aggregator reuse successful
provider responses for five minutes, including empty results. The search cache
is limited to 1,000 entries per aggregator; expired entries and then the
soonest-expiring entries are replaced as it fills. Search keys include the
provider instance, operation, exact query (including search syntax/options),
and any live credential scope. Ordinary searches, canonical matching, and
cover enrichment share these provider responses without changing their ranking
or matching rules.

Concurrent identical search, author profile, book, or edition misses share one
provider fetch. Hardcover throttling uses the remaining callers’ scheduling
deadlines to avoid reserving slots none can use. Each caller can cancel
independently; the upstream fetch is canceled when its last caller leaves. Failures are not cached as empty results, and returned values
are copied so callers cannot modify another request's results. Book responses
are cached before enrichment; enrichment snapshots also track live credential
scopes and input metadata. After a search-provider failure a snapshot is kept
for only five minutes, so the failing provider is retried once per window
rather than on every lookup. Those short-lived snapshots share the 1,000-entry
five-minute cache with search responses, so a large refresh during an enricher
outage can evict recent searches early; they are refetched on next use.
Cover-only providers retain their best-effort empty-result behavior. Raw and
derived author catalogues also include provider scopes; a catalogue fetch uses
one configuration snapshot across its primary, supplemental, and cover reads.

Edition responses retain the existing 24-hour in-memory metadata cache and
10,000-entry shared limit. After provider routing, `hc:dune` and an explicit
Hardcover lookup of `dune` share an entry. Numeric-looking slugs, case-distinct
slugs, and different providers remain distinct; Hardcover still tries the slug
before its numeric-ID fallback. Live Hardcover token changes select a different
cache namespace, and a fetch uses one token across all pages. Old namespaces
expire under the same bounds. Changing the primary metadata provider or the
Google Books key in Settings takes effect on the next lookup, with no restart
(#1771); results that depend on more than one provider (ISBN lookups, author
catalogues, enrichment, series search) are cached per provider set, so a
switch never serves an answer the previous primary built. Direct provider calls remain uncached for callers
that explicitly fetch fresh metadata, and a manual author **Refresh Metadata**
still skips the cached author profile and catalogue (see
`POST /api/v1/author/{id}/refresh` in [API.md](API.md)); its nested edition,
cover and ISBN lookups keep using these caches.

Caches are discarded on restart. Local edition rows can come from partial
imports or embedded book metadata and have no complete-provider-snapshot
freshness marker, so they are not used to satisfy these upstream lookups.
Persistent edition caching would require tracking both completeness and
provider/account freshness separately from local book refresh timestamps.
These caches do not implement daily quota accounting or pause/resume.

### Hardcover daily quota pause

When Hardcover reports zero requests remaining in its daily `RateLimit` bucket,
Bindery persists the reset time in private SQLite settings for that API token.
Further calls using that token stop until the reset, including after a restart.
Short per-minute throttling keeps its existing retry behavior; `Retry-After`
alone is not treated as proof of daily exhaustion. Reset delays must be positive
and no longer than 24 hours; invalid delays are ignored. The stored token
fingerprints (HMAC-SHA256 under a random install-local key, also a private
setting) and reset times are hidden from generic settings endpoints. If either
stored value is corrupt, Bindery logs a warning and starts fresh instead of
blocking every request.

Settings → API Keys shows when the configured token can be used again. When
Hardcover is the primary metadata provider, bulk metadata imports and
background catalogue work stop on the daily hold rather than repeatedly asking
an exhausted key; books a catalogue sync already created still finish their
file matching, searches and summary. When Hardcover is only an enricher, bulk
work carries on without it: held Hardcover calls fail immediately and ISBN
lookups fall through to the other providers. A Hardcover list sync stops before
fetching the list. Retry interrupted imports after the shown time; already
committed records remain, and ABS keeps its checkpoint on the interrupted item.
Scheduled jobs can run again on their next scheduled pass. This does not add
automatic edition-hydration recovery or request accounting.
Different tokens have separate holds, even if they belong to the same account.

### Hardcover request volume of the author profile refresh

The scheduled author profile refresh asks the metadata provider for one author
profile per author. It runs as an hourly tick that refreshes only the authors
whose profile is missing or older than 24 hours, stalest first, and records the
time on each author after a successful refresh. Each author is therefore asked
about roughly once a day, spread over the day instead of in one nightly burst.
It refreshes profiles only; catalogue discovery, series refresh and edition
hydration are separate jobs with their own request costs.

A tick refreshes `ceil(authors / 24)` authors, at most 100, three seconds apart.
For authors whose primary provider is Hardcover, the steady daily cost is one
request per author:

| Authors on Hardcover | Per tick | Requests per day | Free (5,000 per day) | Supporter (50,000 per day) |
|-|-|-|-|-|
| 250 | 11 | 250 | 5% | 0.5% |
| 1,000 | 42 | 1,000 | 20% | 2% |
| 2,400 | 100 | 2,400 | 48% | 4.8% |
| 5,000 | 100 | about 2,400 (each author about every 50 hours) | 48% | 4.8% |

The daily total matches the old nightly job, which also spent one request per
author, so staggering does not lower it. What changes is how it is spent: a
restart, an explicit refresh or a quota hold no longer costs a second full
pass, because an author refreshed within the last 24 hours is skipped. A held
daily quota or a rate limit stops the tick and leaves the remaining authors
stale, and the next hourly tick resumes with the same authors. Authors on
other providers cost no Hardcover requests. An explicit **Refresh Metadata** on
one author is never delayed by this schedule and counts as that author's
refresh for the day. See [#2595](https://github.com/vavallee/bindery/issues/2595).

### Hardcover rejected token pause

When Hardcover answers a request with a JSON 401 (a 401 page that is HTML or plain
text came from a proxy or CDN and does not count), or with a 403 whose body is an
authentication failure (`invalid_token`, `unauthorized`, `invalid_grant` or
"Unable to verify token"), Bindery stops sending requests with that token. A
bulk import, a discovery sweep, a catalogue sync, a list sync and the scheduled
refresh stop at the first rejection instead of asking once per row, and the
import result carries "Hardcover rejected the API token". Server errors (5xx),
a 403 that only describes one query (`insufficient_scope`, `access_denied`,
`invalid_request`) and GraphQL errors inside a 200 response do not start a pause.

The pause is keyed to the token in the same way as the daily quota hold, so it
survives a restart and saving a different token in **Settings → API Keys** lifts
it at once. It also ends after one hour without a save: the next request is
sent as a probe and either clears the hold (Hardcover accepted the token) or
renews it. That is one request an hour for a token that stays bad. **Test
connection** always sends its request, so a token fixed on Hardcover's side can
be retested immediately, and a success lifts the pause. The pause applies to
every Hardcover call, including when Hardcover is only an enricher, a cover or
ISBN source or the list syncer. The hold is stored with the quota holds as a
private setting and is hidden from generic settings endpoints; a corrupt row is
logged and ignored.

### Enhanced Hardcover series data deployment note

**Schema:** enhanced series data uses migration `035`, which creates `series_hardcover_links` and backfills links for existing series whose foreign ID already points at Hardcover. Take a normal SQLite backup before upgrading, then let Bindery apply the migration on startup.

**Feature flag:** token-backed Hardcover series search, manual/automatic series linking, catalog diffs, and missing-book fill are available by default at deployment time, but still require a saved Hardcover API token in **Settings → API Keys** and the **Enhanced Hardcover series** toggle beside it. Set `BINDERY_ENHANCED_HARDCOVER_API=false` only when you need to disable the enhanced endpoints and hide the UI controls for an entire deployment. Existing local series data keeps working when the feature is disabled.

**Operational note:** the enhanced fill action can create wanted/monitored book rows from the linked Hardcover catalog and immediately queue indexer searches. Make sure outbound HTTPS to Hardcover and your configured indexers is allowed before enabling it for production users.

### From v1.9.x to v1.10.0

**Schema:** migration `040` adds `path_remap TEXT` to `download_clients`. Non-destructive; no action required.

**Docker/container networking — qBittorrent and NZBGet** — If you previously saw qBittorrent or NZBGet silently fail to grab torrent/NZB files when using Prowlarr or other indexers with Docker-internal hostnames (e.g. `prowlarr:9696`), this is fixed. Bindery now fetches the content itself and forwards it directly to the download client — qBittorrent and NZBGet never need to resolve the indexer URL.

**Graceful shutdown** — `BINDERY_SHUTDOWN_GRACE` (default `10s`) controls how long the server drains in-flight requests after SIGTERM. `kubectl rollout restart` no longer drops in-flight requests. After request draining, detached background jobs (ABS import, Grimmory sync, manual library scan, startup syncs) are drained for up to `BINDERY_JOBS_DRAIN_GRACE` (default `15s`) before the database is closed, so a deploy mid-import no longer produces "database is closed" errors or (for Grimmory) re-uploads on the next run. The two graces run serially, so the defaults total 25s — under the default Kubernetes 30s `terminationGracePeriodSeconds`; raise both together if you extend either.

**Log level UI toggle** — The **Runtime level** selector in Settings → Logs now immediately affects the log viewer (previously only `BINDERY_LOG_LEVEL` at startup worked).

### From v0.11.x to v0.12.0 (security posture)

**Schema:** no changes. Drop-in binary or image replacement is safe.

**Auth hashing note.** If a very old install predates argon2id (unlikely — argon2id has been the only code path since v0.6.0), log in and change your password to trigger a rehash. All current installs are already on argon2id.

**New env vars (both optional, documented above):**

- `BINDERY_COOKIE_SECURE` — defaults to `auto`. Existing deployments behind Traefik / Caddy / nginx that forward `X-Forwarded-Proto: https` need no action; the cookie now correctly sets `Secure`. Plain-HTTP homelab users on a LAN may need `BINDERY_COOKIE_SECURE=never` if browsers start rejecting the cookie.
- `BINDERY_NOTIFICATIONS_ALLOW_PRIVATE=1` — required if you notify an on-LAN ntfy / Home Assistant / Gotify. Without it, webhook URLs resolving to RFC1918 are rejected at submit time.

**Helm chart (optional but recommended).** New `auth.existingSecret` / `auth.apiKey` value keys render the API key via a Kubernetes Secret instead of a plain env value. Existing releases keep working with the old `env.BINDERY_API_KEY` pattern, but migrating is a one-line upgrade:

```yaml
auth:
  existingSecret: my-bindery-secret  # kubectl create secret generic my-bindery-secret --from-literal=apiKey=...
```

**Response headers.** Every response now sets CSP, `X-Frame-Options: DENY`, `Referrer-Policy`, and — when TLS is in play — HSTS. If you previously embedded the Bindery UI in an `<iframe>`, `X-Frame-Options: DENY` will block it; opt back in for a trusted dashboard origin with [`BINDERY_FRAME_ANCESTORS`](#environment-variables).

### From v0.10.x to v0.11.0

**Schema:** no changes. Drop-in binary or image replacement is safe.

**New features, no action required:**

- **In-process log viewer** at Settings → Logs (last 1 000 entries, colour-coded, DEBUG toggle without restart).
- **UI localization** — English / French / German / Dutch. Auto-detects from `Accept-Language`; override in Settings → General → Language.
- **Root folders** — configure multiple library roots under Settings → Root Folders. Existing single-root installs keep using `BINDERY_LIBRARY_DIR` as the default.
- **Language propagation** — per-author metadata-profile language filters now ride into indexer queries.

### From v0.9.x to v0.10.0 (dual-format)

**Schema:** migration `012_dual_format.sql` adds `ebook_file_path`, `audiobook_file_path`, and `media_type` columns to `books` and copies existing `file_path` data into `ebook_file_path`. Non-destructive; `file_path` is kept for one release as a fallback.

**Existing single-format downloads** show up in the correct format slot after the migration runs on startup — no manual action needed. A book with an imported ebook will not re-queue the ebook on the next sweep but will still search for a missing audiobook.

### From v0.8.x to v0.9.0 (Calibre modes, OPDS, auto-grab kill-switch)

**Schema:** two additive migrations (`011_calibre_mode.sql` plus the new `editions` table). Drop-in safe.

**Calibre mode defaults to Off.** Existing installs that used the v0.8.0 `calibre.enabled=true` boolean are automatically shown as **calibredb CLI** mode in the UI via a back-compat fallback — no re-configuration needed.

**Auto-grab defaults to On** (existing behaviour). Toggle it off in Settings → Metadata Profiles → Auto-grab if you prefer manual grabs, or when bulk-adding large author lists that would otherwise fire thousands of simultaneous indexer queries.

**OPDS** is available at `/opds/` — browse and download your library from KOReader / Moon+ Reader / Aldiko. Authenticates via Bindery username + password over HTTP Basic, or via `X-Api-Key` / `?apikey=` query parameter for scripts. See the [OPDS wiki page](https://github.com/vavallee/bindery/wiki/OPDS).

**Behaviour change — catalogue fetch decoupled from auto-grab.** Unchecking "Auto-grab books on add" no longer silently prevents the book catalogue from loading. The full book list is always fetched; the checkbox only controls whether Bindery immediately sends results to the download client.

### From v0.7.x to v0.8.0

**Schema:** two additive migrations (`008_calibre.sql`, `009_author_aliases.sql`). Drop-in binary or image replacement is safe — existing data is untouched.

**Calibre (optional, off by default).** If you want the new `calibredb` post-import hook, you need the `calibredb` binary reachable from the Bindery process:

- Bindery runs `calibredb` with its own environment minus every `BINDERY_*` variable, so the API key, OIDC client secrets and session secret never reach the executable. Variables such as `PATH`, `HOME` and `CALIBRE_*` still pass.
- When Bindery imports a Calibre library it reads each book's folder and format file names from `metadata.db`; a `books.path` that is not a plain relative path inside the library folder, a `data.name` with a path separator, and a format file that is a symbolic link are skipped with a warning instead of being tracked.
- The distroless official image does **not** ship `calibredb`. Either bind-mount a calibre install into the container or run Bindery outside the distroless image until a `bindery-calibre` variant lands.
- Enable via Settings → Calibre → set library path + binary path → Test connection.
- Existing imports continue to work unchanged while the toggle is off.

**Author aliases — no auto-merge.** Duplicate author rows that existed before the upgrade are not merged automatically. Use the new **Merge authors** modal on the Authors page (or per-author Merge button) to reunite them — the decision needs a human eye.

### From v0.6.x to v0.7.0

**Schema:** no changes. Drop-in binary or image replacement is safe.

**Behavior change — auto-search on add is on by default.** Adding a new author or flipping a book to `wanted` now immediately fires an indexer search. Previously the scheduler waited up to 12 hours. If this is unwanted (e.g. you want to batch-add many authors before any searches fire), uncheck the **Auto-grab books on add** box on the author step of the Add to library dialog. Books that transition to `wanted` via API always trigger a search; a `search_on_status_change` setting will be added later if opt-out is requested — file an issue if you need it.

**Backfill existing libraries (series data):** The `series` and `series_books` tables have existed since v0.1 but were never populated. Authors added before this release therefore have no series rows. After upgrading, run the one-shot reconcile command to backfill series data from OpenLibrary:

```bash
# Docker
docker exec bindery /bindery reconcile-series

# Binary / bare-metal
./bindery reconcile-series
```

The command prints a JSON summary `{"linked":<n>,"skipped":<n>}` and exits. It is idempotent — safe to run more than once. Rate-limiting on OpenLibrary's side means large libraries (hundreds of authors) may take a few minutes; run it in a `screen` or `tmux` session if needed.

After the backfill, the **Series** page in the UI will show all series that OpenLibrary associates with your authors' books.

### From v0.6.x to v0.6.4

No migration steps required. Drop-in replacement.

After upgrading, open **Settings → Indexers**, edit each indexer, and verify the categories field shows the correct IDs for that indexer. All existing indexers retain their previous category list (default `7020`). For indexers with non-standard category IDs add them now — for example SceneNZBs: `7020, 7120, 3030, 3130`.

### From v0.6.x to v0.6.3

No migration steps required. This is a bug-fix release.

- **Standalone binary UI fix** — if you were running v0.6.0–v0.6.2 from a downloaded archive and saw only `.gitkeep` at `http://localhost:8787`, this is fixed. Re-download the v0.6.3 archive for your platform.
- **Protocol routing** — torznab (torrent) indexers now route grabs to qBittorrent; newznab (Usenet) indexers route to SABnzbd. If you previously had torrent grabs fail silently, remove any failed queue entries and re-grab.
- **qBittorrent credential fields** — the Settings form now shows Username/Password fields. Existing qBittorrent clients already have the correct values stored; the UI change is cosmetic.

### From v0.5.x to v0.6.x

The auth overhaul (first installable in v0.6.1; `v0.6.0` tag's release binaries never built) is fully backwards-compatible on existing installs:

- The new `users` table and `auth.*` settings are added by an additive migration. No manual step required.
- If you had `BINDERY_API_KEY` set, it **seeds** the new key on first boot so existing integrations keep working. After that the key lives in the database; the env var is inert and can be removed. Leaving it set won't hurt but it no longer drives runtime behaviour.
- Your next visit to the UI will redirect to `/setup` to create the admin account.
- If you rely on calling the API without an API key (because `BINDERY_API_KEY` was unset in v0.5), switch to `local-only` mode after setup to preserve that behaviour for in-cluster traffic, or update your callers to send `X-Api-Key`.

### Backup before upgrade

Always snapshot the SQLite database before a minor-version bump:

```bash
curl -X POST -H "X-Api-Key: ..." http://bindery:8787/api/v1/backup
```

or via the UI: **Settings → Logs → Backup & Restore → Create Backup.** Backups land in `$BINDERY_DATA_DIR/backups` (default `/config/backups`).

### Scheduled backups

**Settings → Logs → Backup & Restore → Scheduled backups** makes Bindery back up its database on its own: off (the default), daily or weekly. It is admin only, and a change applies within an hour without a restart.

- Scheduled backups go into the same folder as manual ones, named `bindery_<UTC time>__scheduled.db`. They are restored the same way.
- **Scheduled backups to keep** (default 7, from 1 to 365) is how many of them stay. Older ones are deleted after a new one has been written. Backups you create yourself and safety backups (such as `..._pre-fk-cleanup.db`) are never deleted, whatever their label. Renaming a scheduled backup so it no longer ends in `__scheduled.db` also takes it out of rotation.
- A backup is due 24 hours or 7 days after the last scheduled one, judged from the file names, so a restart neither skips nor repeats it. Bindery checks at startup and then hourly.
- It does not stop the app. The copy is read over its own read only connection, so sign in, the UI and imports carry on.
- **Disk space.** Each backup is about the size of the database, so allow `keep + 1` times that (the new copy is written before the old one goes). A run that would not fit, with 64 MiB to spare, is not started (this check is skipped on Windows), and nothing old is deleted to make room.
- A failed run is written to the log, shows in the Dashboard health list until a later run succeeds, and is tried again an hour later. If the disk is full, delete old backups by hand.

### Restoring a backup

A restore is staged, not applied: `POST /api/v1/backup/{filename}/restore` (admin only) checks the backup and copies it to `<database path>.restore-pending`, and the next start swaps it in. Restart Bindery to finish it.

- **What is refused.** The restore answers an error, and nothing is staged, for a file that is not a sound SQLite database, for one with no `schema_migrations` table (not a Bindery backup), for one with a non-empty `-wal` file beside it in the backups folder (`400`, naming the log; the message names the backup file, not a server path; checkpoint it with `PRAGMA wal_checkpoint(TRUNCATE)` using `sqlite3` on the host, or remove the `-wal` file if you do not want it, and try again), and for one made by a newer Bindery than the one running (`409`, naming its schema version and the newest this build knows). Starting on such a file would leave the instance unable to start. The same checks run again at the start, which moves a file that fails them to `<database path>.restore-failed` and keeps the live database. The start also refuses a file you staged by hand with a non-empty write-ahead log beside it (`<database path>.restore-pending-wal`), because only the main file is swapped in and what the log holds would be lost; the log moves with it to `.restore-failed-wal`. A log that cannot be read at all (a permission or input/output error) is refused the same way. The staged file moves first, so nothing can be installed afterwards; if its log cannot be moved after it (or Bindery is stopped between the two moves), the log stays as `<database path>.restore-pending-wal`, and the next start, or the next restore you stage, sets it aside as `<database path>.restore-orphaned-log` instead of reading it as the log of a later file. Nothing is deleted. Cancelling a staged restore removes its log too. Orphaned logs are never pruned: look for `<database path>.restore-orphaned-log` and `<database path>.restore-orphaned-log.1`, `.2` and so on. They are leftovers of refused restores and are safe to delete once you have confirmed the live database is healthy. An earlier refused file's `.restore-failed-wal` is moved there too before a new refused file takes the `.restore-failed` name. `<database path>.restore-failed` holds one refused file at a time: a newer refusal replaces the earlier refused file, and that file's log is moved to `.restore-orphaned-log` (before this change the earlier set was deleted). The start also stops with an error if it cannot even stat `<database path>.restore-failed` or `<database path>.restore-failed-wal` (a damaged inode, or an input/output or stale handle error on exactly those files), the same as for every other file it checks; move the named file out of the data directory and start again. Checkpoint such a copy first (`PRAGMA wal_checkpoint(TRUNCATE)` in `sqlite3`) and stage it again.
- **The replaced database is kept.** When the swap happens, the live database is renamed to `<database path>.pre-restore` (and its write-ahead log to `.pre-restore-wal`, which is the name SQLite looks for) instead of being overwritten. Two generations are kept: a second restore moves the first pair to `<database path>.pre-restore.1`, and a third deletes that one. So restoring a wrong file twice does not lose the original, but a third restore does. To undo a restore, stop Bindery, delete the restored `bindery.db` and its `-wal` and `-shm` files, and rename the `.pre-restore` files back (including the `-wal`). Each pair is a full copy of the database, so allow room for two extra copies, and delete them yourself when you no longer need them. The restored database is stamped as modified at the time of the swap, so the automatic backup before the next upgrade treats it as written after any older backup.
- **A restore cut short.** If Bindery is killed after the database was set aside and before the staged file went in, the next start finds no `<database path>` but a `.pre-restore`. When a staged file is waiting, it moves the `.pre-restore` pair back first and then checks the staged file as usual, so the restore finishes, or, if it is refused (older than 7 days, a write-ahead log beside it, not a sound database), you are on the database you had before it. When no staged file is waiting, Bindery does not start: it cannot tell a cut short restore from a database you deleted on purpose, and the error names the `.pre-restore` file. To start from it, rename it (and its `-wal`) to `<database path>`; to start empty, rename or delete the `.pre-restore` files. Bindery never creates an empty database beside a kept copy. A write-ahead log left with no database to belong to is renamed to `<database path>.orphan-wal` rather than deleted. A kill while an older copy was being rotated to `.pre-restore.1` can leave `.pre-restore-wal` with no `.pre-restore` beside it. Bindery writes an empty `.pre-restore.rotating` file for the length of that rotation, and only when it finds that file, with `.pre-restore` itself absent, does the next start move the log to `.pre-restore.1-wal`, beside the file it came from. A lone `.pre-restore-wal` without it (for example left behind when you undid a restore by hand and renamed only the main file) is never paired with anything: Bindery does not start and the error names the file. Move it out of the data directory, or rename it to the `-wal` of the file it came from. If Bindery cannot read the state of one of these files (a network file system error, not a missing file), it does not start and the error names the file. The offline `db-check` and `db-repair` commands refuse in the same way when `<database path>` is missing and a `.pre-restore` exists, rather than creating an empty database, and say to rename the kept file back or move it away. If Bindery cannot write the `.pre-restore.rotating` file (no free inodes or directory entries), a second or later restore does not run: the start fails with that error before anything is moved, the staged file stays pending, and the next start finishes the restore once there is room. It never skips the rotation, because that would overwrite the kept copy.
- **A staged restore can be cancelled.** **Settings, Logs, Backup & Restore** shows a notice while one is waiting, with the backup, when it was staged and a **Cancel restore** button. The API has `GET /api/v1/backup/pending-restore` and `DELETE` on the same path (both admin only). Cancelling removes the staged copy, not the backup.
- **It expires.** A restore staged through the API is discarded if Bindery starts more than 7 days later: the file is moved to `<database path>.restore-failed` and the log says why. Without this, a restart for an unrelated reason weeks later (an image update, a node drain) swapped an old backup in and dropped everything saved since. A file you copy to `<database path>.restore-pending` yourself, as the rollback notes describe, does not expire, and a leftover note from an earlier staging is ignored because it is tied to the staged file's size and time. The size must match exactly; the time may differ by up to 2 seconds, because some network file systems (NFS, SMB) round modification times, and when it does the file's own modification time starts the 7 days. A note dated more than 5 minutes ahead of the clock (the clock was wrong when the restore was staged) cannot be aged, so it is refused: the file is moved to `<database path>.restore-failed`, the live database is kept, the log says why, and the Backup & Restore notice reports it before the restart. A lead of under 5 minutes is treated as clock noise and counted from the note's own time.
- If old backups could not be removed, nothing more is deleted and the health list says so until a later rotation works.
- A scheduled file dated in the future (the clock was moved back) is left alone: it is not counted or deleted, and does not delay the next backup.

The backups sit on the same disk as the database by default, so they do not protect against losing that disk. Copy them somewhere else as well, and read the next section before you choose where.

### What a backup contains, and how to treat it

A backup is a whole-database copy (`VACUUM INTO`), and every credential Bindery
holds is stored in the database in plain text. So a backup file contains, in the
clear:

- indexer and Prowlarr API keys
- download client passwords and API keys
- OIDC client secrets (except any supplied through `BINDERY_OIDC_<ID>_CLIENT_SECRET`). A secret stored before the variable was set stays in the database and in backups until the provider is deleted and re-added
- the session signing secret and the Bindery API key
- Hardcover, Audiobookshelf and any other external service tokens

**Treat a backup file exactly like the credentials inside it.** Do not attach one
to a bug report or a support thread, do not leave one in a directory served to
the network, and do not sync one to a location where you would not store those
credentials directly.

This is the deliberate posture, not an oversight, so it is worth saying why. The
process has to be able to read these credentials in order to use them, so a key
kept beside the database would be obfuscation rather than protection: it would
not stop anyone who can already read the container's filesystem, which is the
only attacker an encrypted database would otherwise be defending against.
Encrypting at rest with an **operator-supplied** key would genuinely protect
backups and cold copies, at the cost of key management landing on you, restores
requiring the key, and a lost key meaning every credential is re-entered by hand.
That trade is tracked in [#2269](https://github.com/vavallee/bindery/issues/2269)
and has not been taken.

Redacting secrets out of a backup is **not** on the table: a restored instance
with no working credentials is a broken instance. The sharable, secret-free
config export is tracked separately as
[#1789](https://github.com/vavallee/bindery/issues/1789).

Note that the v1.33.0 write-only credential APIs (#2212, #2213) are a different
control. They stop stored secrets being served back to a browser or an API
client. They have no bearing on a file on disk and were never meant to.

## See also

- [Wiki: Reverse-proxy & SSO setups](https://github.com/vavallee/bindery/wiki/Reverse-proxy-and-SSO) — Traefik / Caddy / Nginx / Authelia / Authentik recipes
- [Wiki: Troubleshooting](https://github.com/vavallee/bindery/wiki/Troubleshooting) — permission-denied, path-remap, import failures
- [Wiki: Migrating from Readarr](https://github.com/vavallee/bindery/wiki/Migrating-from-Readarr) — step-by-step with known failure modes
