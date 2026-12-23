# Metrics

Bindery serves Prometheus metrics at `GET /metrics` in the text exposition format. Under `BINDERY_URL_BASE` the path moves under the prefix, like every other route (`/bindery/metrics` for a base of `/bindery`).

## Access

`/metrics` is mounted at the router root, ahead of authentication, CSRF and the `X-Requested-With` check. It needs no session and no API key, and Bindery's API key is not accepted there either, because a Prometheus scrape config would otherwise have to carry it. It is served on the same port as the UI and API.

Nothing on the endpoint names a user, a book, a path or a URL, but it does show what Bindery is doing, which download client types you run, and when searches and manual grabs happen. If Bindery is reachable from outside your network, keep `/metrics` off the public side: a NetworkPolicy, a firewall rule, or a reverse proxy rule that refuses the path.

## Label bounds

Every label comes from a fixed set, and a value outside the set is recorded as `other`. Titles, authors, file paths, user ids, URLs, and the names you give your indexers and download clients are never labels. The indexer and download client labels carry the configured *type* (`torznab`, `qbittorrent`), not the name.

| Label | Values |
| --- | --- |
| `media_type` | `ebook`, `audiobook`, `other` |
| `source` | `auto`, `manual`, `other` |
| `stage` | `usenet-junk`, `non-book`, `relevance`, `language`, `pack-spec`, `other` |
| `reason` | the fixed reason codes listed under Search drops, plus `other` |
| `client_type` | `sabnzbd`, `nzbget`, `transmission`, `qbittorrent`, `deluge`, `rtorrent`, `slskd`, `other` |
| `indexer_type` | `newznab`, `torznab`, `other` |
| `state` | every download state (`grabbed`, `downloading`, `completed`, `importPending`, `importing`, `imported`, `failed`, `importFailed`, `importBlocked`, `importExternal`, `importHeld`), plus `other` |
| `job` | the scheduler's job names, fixed in code (`check-downloads`, `search-wanted`, `scan-library` and so on) |
| `route` | the matched route template (`/api/v1/book/{id}`), or `other` |

The scheduler metrics' `job` label collides with the `job` label Prometheus puts on every scraped series (the scrape job, usually the Service name). Unless the scrape config sets `honor_labels: true`, Prometheus keeps its own value and renames Bindery's to `exported_job`, so a query for the background job name reads `exported_job="check-downloads"`.

## Reference

### HTTP

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `bindery_http_requests_total` | counter | `method`, `route`, `status` | Requests served. `method` is the standard HTTP method or `OTHER`. |
| `bindery_http_request_duration_seconds` | histogram | `method`, `route` | Time to handle a request. |

### Scheduler

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `bindery_scheduler_runs_total` | counter | `job`, `result` | Background job runs. `result` is `ok`, or `panic` when the job panicked and was recovered. |
| `bindery_scheduler_run_duration_seconds` | histogram | `job` | Job run time. |
| `bindery_scheduler_last_success_timestamp_seconds` | gauge | `job` | Unix time the job last finished without panicking. Absent until the job has run once since startup. `time() - bindery_scheduler_last_success_timestamp_seconds` is how long ago that was. |

A job that logs an error and returns is still `ok` here: jobs report problems through the log and the UI, and only a panic counts as a failed run.

### Grabs and download clients

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `bindery_grabs_total` | counter | `media_type`, `source`, `result` | Releases sent to a download client. `source` is `auto` for the scheduler's search and `manual` for a grab a person asked for (the search page, a retry, approving a pending release). `result` is `ok` when the client accepted the release and returned an id Bindery can track, otherwise `error`. `source` was added after the other two labels: a sum by `media_type` and `result`, or a selector on either, still returns the same totals. |
| `bindery_grabs_from_filtered_total` | counter | `stage` | Manual grabs of a release the search had dropped, taken from the Filtered section of the search page, labelled by the stage that dropped it. Counted only when the download client accepted the release. The stage comes from the server's own record of the search, not from the request. |
| `bindery_download_client_requests_total` | counter | `client_type`, `result` | Every HTTP request Bindery makes to a download client: adds, the import poll, removals, connection tests. `result` is `ok` for a 1xx to 3xx answer, `rejected` for 4xx, `error` for 5xx or a request that never got an answer (refused, timed out, TLS failure). |
| `bindery_download_client_request_duration_seconds` | histogram | `client_type` | Download client request latency. |

`rejected` includes the session handshakes some clients use on purpose: Transmission answers the first request of a session with 409, and qBittorrent answers 403 when its cookie expires and Bindery logs in again. A steady trickle of `rejected` is normal. Alert on `error`.

Fetching a `.torrent` file from an indexer on a client's behalf is not a download client request and is not counted here.

### Search drops

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `bindery_search_releases_dropped_total` | counter | `stage`, `reason` | Releases a search dropped. Counted each time a search runs, so a release dropped by two searches counts twice, and an interactive search counts as well as the scheduled ones. |

Stages and reason codes. Reasons are a fixed list of codes, not the sentences shown in the Filtered section, so no title, author, release name, URL, indexer name or rejected word ever appears in a label.

| Stage | Meaning | Reason codes |
| --- | --- | --- |
| `usenet-junk` | The name looks like a piece of a usenet post, not a release. | `raw_posting` (RAR, PAR2, SFV, yEnc or `[N/M]` article), `chapter_fragment` (one chapter or part), `audio_part` (one part of a multipart audiobook) |
| `non-book` | The release is not book content. | `video_markers` (resolution, codec or rip tag), `web_rip_tag` (WEB-DL or WEBRip with nothing marking an audiobook), `non_book_category` (the indexer filed it under a movie, TV, console or PC category) |
| `relevance` | The release does not look like the wanted book. | `keywords_mismatch` (title or author words absent), `words_between` (the words are there with others between them or a different number), `different_author`, `summary_guide`, `rejected_word` (your Rejected words setting), `another_title`, `later_number`, `main_title_only` (only the main title, with a sibling or sequel signal), `runs_on` (the title runs into a longer one), `series_name_only` |
| `language` | The release name or the indexer's language attribute is outside the profile. | `language_tag`, `language_attr` |
| `pack-spec` | The automatic search refused a pack of several books. | `multi_book_pack` |

A reason the mapping does not know is counted as `other`, which is a signal that a new rule needs a code. The `pack-spec` stage is counted only on the automatic search, and only when the pack check was the first check to refuse the release. The interactive search labels packs instead of refusing them, so they are not drops there. Decision checks other than the pack check (quality, blocklist, delay and so on) are not counted.

How to read these:

- Drops are not errors. Most drops are right: in the corpus behind #3455 (releases from past bug reports, so not a sample of real traffic) about 7 in 10 of the drops were correct junk removal. A drop count by itself says nothing about false drops.
- `bindery_grabs_from_filtered_total` is a lower bound on false drops, not a rate. Someone grabbing a release out of Filtered is the best signal available that the filter was wrong, but a person who never opens the Filtered section never overrides anything, and a person may grab a dropped release for a reason other than it being the right book.
  - Do not divide it by `bindery_search_releases_dropped_total`. The drop counter moves with how often anyone searches: a repeated search, a dual-format book (two searches) and every scheduled sweep count the same release again, while a grab happens once. Read the from-filtered counter on its own, as "at least this many drops were wrong in this period".
  - It can only carry the stages `relevance` and `language`, the two the Filtered section offers. The list is capped at 100 releases per search, so a drop beyond the cap can never be grabbed from it.
  - Only the grab button on the search page counts. Approving a pending release and retrying a failed download are `manual` grabs but never from Filtered. A forced regrab of a release counts again.
  - The stage is the one from the grabbing user's own latest search that returned the release, kept on the server. Another user's search cannot change it. Two tabs of one user share it, and the later search wins.
- Free text searches (the Search page's query box) run the junk and non-book filters but count nothing. `usenet-junk` and `non-book` drops come from book searches only.
- The series are global: no user, book or indexer label. Anyone who can read `/metrics` can see when searches and manual grabs happen, and that a Rejected words setting is in use (`rejected_word` moves). `/metrics` is unauthenticated as before, so keep it off the public side as the Access section says.
- Nothing here leaves the install. Bindery's telemetry ping carries no search or filter fields.

### Imports

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `bindery_imports_total` | counter | `media_type`, `result`, `reason` | Import outcomes. `result` is `imported`, `failed` (left in `importFailed`, retried automatically) or `blocked` (left in `importBlocked`, needs you). `reason` is `none` for an import. |

Each failure is counted once per attempt, so a download that fails three times before it imports counts three failures and one import.

`reason` is derived from the failure message shown on the Queue page, after dropping the quoted paths, titles and release names it embeds. It is best effort: an unrecognised message is `other`.

| Reason | Covers |
| --- | --- |
| `path_missing` | The download's files are not where the client says, on this host. Usually a missing PathRemap or a file moved after the download. |
| `no_files` | No book files in the download, only files too small to be a book, or an archive nothing has extracted. |
| `unmatched` | The download could not be matched to a book in the library. |
| `rejected_format` | Refused by format: the quality profile, a file of the other media type, video content, or a pack linked to one book. |
| `rejected_language` | The file's declared language is not allowed. |
| `rejected_content` | The content check found a different book in the file. |
| `conflict` | Another book already owns the destination, or two files would land on the same name. |
| `placement` | Copying, moving, linking or recording the files failed, the destination is invalid, no library folder is set, or a drop folder hand off failed. |
| `source_gone` | The download disappeared from the client before it could be imported. |
| `retry_limit` | The automatic retries ran out. |
| `other` | A failure message none of the above recognises. |

### Indexers

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `bindery_indexer_requests_total` | counter | `indexer_type`, `result` | Searches against one indexer. One book search across three indexers counts three. `result` is `ok`, `error`, `timeout`, or `quota` when the indexer's daily query cap ran out part way through. |
| `bindery_indexer_request_duration_seconds` | histogram | `indexer_type` | Time for one indexer to answer one search, including every query variant Bindery tried against it. |

An indexer skipped because it is in a rate limit cooldown or already at its daily cap is not searched and not counted.

### Queue

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `bindery_queue_items` | gauge | `state` | Download records in each state, across every user. |

The gauge is counted from the database when Prometheus scrapes, with one `COUNT ... GROUP BY status` over an indexed column. A count answers every scrape for 10 seconds, so the value is at most that old and the database is asked at most once per 10 seconds however often `/metrics` is requested. Every known state is reported, at 0 when empty. If the count does not finish within 2 seconds, or fails, that scrape leaves `bindery_queue_items` out rather than failing the whole scrape, and the next scrape tries again.

`imported` and `failed` are terminal states and only grow until history is cleared, so for a dashboard of what is in flight use the other states.

### Build and runtime

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `bindery_build_info` | gauge | `version`, `commit`, `date` | Always 1. The labels identify the running build. |
| `go_*`, `process_*` | various | | The Go runtime and process collectors: goroutines, memory, CPU, open files. |

## Example queries

```promql
# HTTP 5xx ratio over 5 minutes
sum(rate(bindery_http_requests_total{status=~"5.."}[5m]))
  / sum(rate(bindery_http_requests_total[5m]))

# Import failure ratio over an hour, failed and blocked together
sum(increase(bindery_imports_total{result!="imported"}[1h]))
  / sum(increase(bindery_imports_total[1h]))

# Hours since the download poller last finished cleanly
(time() - bindery_scheduler_last_success_timestamp_seconds{exported_job="check-downloads"}) / 3600

# Download client errors per second by type
sum by (client_type) (rate(bindery_download_client_requests_total{result="error"}[5m]))

# Manual grabs taken out of Filtered, by stage, over 30 days (a lower bound on false drops)
sum by (stage) (increase(bindery_grabs_from_filtered_total[30d]))

# Releases dropped per stage and reason over a day
sum by (stage, reason) (increase(bindery_search_releases_dropped_total[1d]))

# Share of grabs a person asked for
sum(increase(bindery_grabs_total{source="manual"}[7d])) / sum(increase(bindery_grabs_total[7d]))

# What is in the queue right now
sum by (state) (bindery_queue_items{state!~"imported|failed"})
```
