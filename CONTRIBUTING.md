# Contributing to Bindery

Thanks for your interest. Bindery is a single-maintainer project that takes PRs, issues, and feedback via [GitHub](https://github.com/vavallee/bindery/issues). The goal is a small, reliable, audited codebase — PRs that narrow the diff and tighten guarantees are preferred over PRs that add surface area.

For quick questions about dev setup, build failures, or whether an idea fits scope, the Discord server is usually faster than opening an issue: [discord.gg/RpuYYRM9cZ](https://discord.gg/RpuYYRM9cZ). **Do not** post security vulnerabilities there — see [Reporting security issues](#reporting-security-issues) below.

## Prerequisites

- Go 1.26+
- Node.js 22.22.2+ (CI uses 26)
- Docker (for container build verification)

## Build

```bash
# Backend only
go build ./cmd/bindery

# Frontend
cd web && npm ci && npm run build

# Full image (multi-arch rehearsal)
docker buildx build --platform linux/amd64,linux/arm64 -t bindery:local .

# Release cross-compile rehearsal (no publish, no tag)
goreleaser release --snapshot --clean
```

## Project layout

```
bindery/
├── cmd/bindery/           # Application entry point
├── internal/
│   ├── api/               # HTTP handlers (chi router)
│   ├── auth/              # Argon2id passwords, HMAC sessions
│   ├── db/                # SQLite repository layer + migrations
│   ├── models/            # Domain types
│   ├── metadata/          # Metadata providers and aggregator
│   ├── indexer/           # Newznab/Torznab client + multi-indexer searcher
│   ├── downloader/        # Usenet, torrent and slskd clients
│   ├── importer/          # Filename parser, renamer, scanner
│   ├── notifier/          # Webhook dispatcher
│   ├── scheduler/         # Background job runner (cron)
│   ├── webui/             # go:embed for React dist
│   └── config/            # Environment-based configuration
├── web/                   # React frontend (Vite)
├── charts/bindery/        # Helm chart
├── docs/                  # User, deployment and API docs
└── .github/workflows/     # CI/CD
```

## Quality & security checks

Every push to `main` / `development` and every pull request runs through the full check matrix in [`.github/workflows/ci.yml`](.github/workflows/ci.yml). What a release tag (`v*`) waits for is narrower, see [Release gating](#release-gating).

### Backend (Go)

| Check | Tool | Scope |
|-------|------|-------|
| Formatting | `gofmt` (enforced via `golangci-lint`) | All `.go` files — no unformatted code reaches `main` |
| Static analysis / lint | `golangci-lint v2.11.4` (`--timeout=5m`) | Full repo. Enabled linters (see `.golangci.yml`): `govet`, `staticcheck`, `errcheck`, `unused`, `ineffassign`, `revive`, `gosec`, `errorlint`, `noctx`, `misspell`, plus the resource-leak detectors `bodyclose`, `sqlclosecheck`, `rowserrcheck` |
| Vet | `go vet` (via `golangci-lint`) | Full repo |
| Vulnerability scan | `govulncheck ./...` | Resolves every imported symbol against the Go vulnerability database; fails on known CVEs in the transitive module graph |
| Unit / integration tests | `go test ./cmd/... ./internal/... ./tools/... ./tests/integration/... ./tests/security/...` | All packages; test DBs use in-memory SQLite (`db.OpenMemory`) so no disk state leaks between runs |

### Frontend (React + TypeScript)

| Check | Tool | Scope |
|-------|------|-------|
| Type-check | `tsc --noEmit` (`npm run typecheck`) | Strict mode; full `web/src/**` |
| Lint | ESLint 10 flat config (`npm run lint`) | `@eslint/js` + `typescript-eslint` + `eslint-plugin-react-hooks` + `eslint-plugin-react-refresh` |
| Build | `tsc -b && vite build` (`npm run build`) | Emits the embedded SPA. Build failures (import errors, TS errors, missing assets) block the pipeline |
| Unit tests | `vitest run --passWithNoTests` | Runs when tests exist (`@testing-library/react` + `jsdom` configured) |

### Container & dependency supply chain

| Check | Tool | Scope |
|-------|------|-------|
| Image build | `docker/build-push-action@v6` with `linux/amd64` + `linux/arm64` | Multi-stage build using distroless `nonroot` base — no shell, no package manager, no root user |
| Base image pinning | Dockerfile pins distroless digest | Protects against upstream tag-mutation |
| Provenance / attestations | GitHub Actions OIDC (`id-token: write`) + `attestations: write` permissions | Published container has attached SLSA provenance |
| Helm chart | `charts/bindery/` linted (`helm lint --strict`) and image tag auto-bumped per release tag | On a `v*` tag, `deploy-prod` writes the release version (a tag such as `1.51.0`, not a digest) to `image.tag` in `values.yaml` and `appVersion` in `Chart.yaml` on `main` via a CI commit (`[skip ci]`). Merges to `main` do not change it |
| Dependency pinning | `go.sum` (Go), `package-lock.json` (npm), `charts/bindery/Chart.yaml` (Helm) | All committed; `npm ci` refuses to install if the lockfile drifts |

### Dependency licences

Bindery is **MIT** and statically links its Go dependencies, so every module becomes part of a combined work we distribute as release binaries and a container image.

- **Check the `LICENSE` of any new Go module or npm package before adding it**, in the module cache rather than by reputation.
- **Copyleft licences — GPL, AGPL, SSPL, BUSL, CC-BY-NC — cannot be linked in.** There is no partial-use exemption under static linking.
- Permissive (MIT, BSD, Apache-2.0, ISC, MPL-2.0) is fine. Apache-2.0 additionally requires shipping the dependency's `NOTICE`.
- `THIRD_PARTY_LICENSES.md` is generated and **CI fails on drift** — regenerate it when dependencies change instead of editing it by hand.

Dependency licences constrain what the binary may **link**. A separate question is what a deployment may **do with the data** Bindery fetches at runtime — Hardcover, for one, excludes aggregated user ratings from commercial use. That is recorded in [docs/third-party-data.md](docs/third-party-data.md).

The trap worth knowing about: the *arr projects are GPL-3.0, so their dependency choices are safe for them and not for us. `github.com/creditx/go-fuzzywuzzy` (GPL-3.0) reached shipped MIT binaries this way, and the obvious alternative port carries the same licence.

### Credentials & secrets

Bindery is deliberately **credential-free in source**. The CI pipeline enforces this:

- **Secret scanning** — GitHub's native Push Protection + Secret Scanning is enabled on `vavallee/bindery`. Commits containing a detected token (AWS keys, Google API keys, GitHub PATs, etc.) are blocked at push time.
- **No runtime secret required to ship** — the image runs without any env var. `BINDERY_API_KEY` is a one-time seed; the real key is generated on first boot and stored in SQLite. The session-signing HMAC secret is likewise generated at bootstrap and never travels via env.
- **Passwords** — hashed with argon2id (OWASP 2024 parameters). Nothing reversible is stored.
- **Session cookies** — `HttpOnly` + `SameSite=Lax`, signed HMAC-SHA256. Not JWT; the cookie is self-contained. Logout records a server side revocation, and rotating the signing secret invalidates every session.
- **Per-IP login rate limit** — 5 failures / 15 minutes → `429`. Blocks credential-stuffing on publicly exposed deployments.
- **Downstream integrations (SABnzbd, qBittorrent, indexer API keys, Google Books, Hardcover)** — stored only in the SQLite DB after you enter them in the UI, never committed, never logged in plain text. `GET /setting` filters `auth.*` keys so they cannot be exfiltrated via the generic settings API.

### Release gating

Tag pushes (`v*`) run the jobs in `.github/workflows/ci.yml`. What gates what on a tag:

1. `test` (Go tests, frontend build, frontend tests) gates both `image` and `goreleaser`. Neither starts unless it passes.
2. `image` needs only `test`. It builds and pushes the `linux/amd64` + `linux/arm64` image, including the `X.Y.Z` and `latest` tags. It does not wait for `goreleaser` or the smoke test, so a tag whose later jobs fail has still moved `latest`.
3. `goreleaser` needs only `test`. It aborts if `CHANGELOG.md` has no section for the version, then cross-compiles `linux/{amd64,arm64,armv7,armv6}`, `darwin/{amd64,arm64}`, `windows/{amd64,arm64}` and attaches SHA-256 checksums to the GitHub Release (`bindery_X.Y.Z_checksums.txt`). It does not wait for the image build.
4. `predeploy-smoke` needs `image`. `deploy-prod` needs `image`, `goreleaser` and `predeploy-smoke`. `notify-discord` needs `image` and `goreleaser`.

`lint` (golangci-lint, govulncheck, frontend lint and typecheck), `licenses`, `smoke` and the `race` shards also run on a tag, but in parallel: no release job depends on them, so a failure there does not stop the image or the GitHub Release. `lint` blocks earlier instead, as a required check on pull requests into `main`.

In short: a red `test` publishes nothing. A red lint, vulnerability or race run on the tag itself does not hold the release back, and the image and the GitHub Release can each publish without the other.

### Running the full local check suite

The fastest path is the one-shot target, which runs the same things the gating
CI checks run:

```bash
make check
```

That is equivalent to the commands below; run them individually while iterating:

```bash
# Go: format, vet, lint, vuln scan, test
gofmt -l . | tee /dev/stderr | (! read)        # fails if any file is unformatted
make filesize-check
go vet ./...
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.11.4
golangci-lint run --timeout=5m
# Pinned to the same revision CI installs; @latest can disagree with CI.
go run golang.org/x/vuln/cmd/govulncheck@d1f380186385b4f64e00313f31743df8e4b89a77 ./...
go test ./cmd/... ./internal/... ./tools/... ./tests/integration/... ./tests/security/...
make test-race   # make check runs this too

# Frontend: lockfile-strict install, lint, typecheck, build, tests
cd web
npm ci
npm run lint
npm run typecheck
npm run build
npm test
cd ..

# Docker: cross-arch build smoke test
docker buildx build --platform linux/amd64,linux/arm64 -t bindery:local .

# Release rehearsal (no publish, no tag)
goreleaser release --snapshot --clean
```

### Which checks actually block a PR

Bindery runs a deliberately heavy security suite (CodeQL, Semgrep, gosec, Grype,
Checkov, Hadolint, gitleaks, ZAP DAST, SBOM, Scorecard). **Most of those are
advisory** — they surface findings in the Security tab but do not block merge,
and some go red for reasons unrelated to your change (e.g. *Container Scan*
flagging a CVE in the base image). Only **lint**, **validate (Go)**,
**Security Summary** and **codecov/patch** are required to merge. If a non-required scan is red,
mention it in the PR and a maintainer will tell you whether it's pre-existing.

New/changed lines should be ≥70% covered (enforced on the patch via Codecov);
doc- and config-only PRs have no measured lines and pass automatically.

## Database migrations — numbering convention

Schema changes are additive SQL files in `internal/db/migrations/`, applied
idempotently at startup, named `NNN_short_description.sql`.

- **Use the next free number.** Look at the highest existing file and add one,
  then **check the open pull requests too**. "Next free" computed against `main`
  alone is wrong whenever another branch has already claimed a number and has not
  merged yet, and announcing a number reserves nothing. Only a pushed file is
  visible to anyone else.
- **Gaps in the sequence are intentional** (`086`, `096` and `134`, for example);
  numbering follows the filename prefix, not slice position. Don't fill a gap.
  `010_noop.sql` is a deliberate no-op that keeps version 10 valid for databases
  written by the old positional runner, so leave it alone.
- Two files sharing a number are rejected at boot (the duplicate-version guard),
  so if your branch and `main` both added `0NN`, **renumber yours** to the next
  free slot when you rebase.
- Migrations are forward-only and must not destructively rewrite existing rows.

## Adding a new integration

The three most common contributions are a new metadata source, a new download
client, and a new indexer. They are wired up very differently, so it is worth
knowing which shape you are dealing with before you start.

### A metadata provider (interface based)

Implement `metadata.Provider` (`internal/metadata/provider.go`). That is the
required surface: `Name`, `SearchAuthors`, `SearchBooks`, `GetAuthor`,
`GetBook`, `GetEditions`, `GetBookByISBN`.

Extra capabilities are **optional interfaces**, discovered by type assertion
rather than declared up front. Implement only what your source supports:

| Interface | Gives you |
|-----------|-----------|
| `metadata.SeriesCatalogProvider` | Series search and ordered series catalogues |
| `metadata.CoverProvider` | Cover art lookup |
| `metadata.EditionsBatchProvider` | Editions of many works in fewer requests |
| `metadata.CacheScopedProvider` | Bind live credentials/options to a provider cache request |

Register the provider in `cmd/bindery/main.go`, at the
`metadata.NewAggregator(primaryProvider, enrichers...)` call. A source is either
the *primary* (the one that defines canonical identity) or an *enricher* (one
that fills gaps). Most new sources are enrichers.

Search and edition cache identity includes the provider instance. Providers with
live credentials or context-dependent query options must implement
`CacheScopedProvider`: return a provider bound to the resolved configuration and
an opaque scope that changes with that configuration. Keep credentials out of
scope strings. The bound provider must use the same snapshot for all pages and
retries and retain optional capabilities such as author catalogues and cover
lookup. Immutable providers need no extra implementation. See
[metadata request caching](docs/DEPLOYMENT.md#metadata-request-caching) for TTLs,
bounds, and cancellation behavior.

Return `metadata.ErrProviderNotConfigured` when credentials are missing, rather
than an error. The aggregator treats it as "skip me" instead of a failure, which
is what lets an unconfigured provider stay registered without generating noise.

### A download client (switch based)

There is no interface here. `models.DownloadClient.Type` is a string and
`internal/downloader/` switches on it, so adding a client means adding cases by
hand. Missing one is the usual way a new client ends up half working.

**Required**, in `internal/downloader/adapter.go`: `TestClient`, the dispatch
switch, `RemoveDownload` and `GetStalledIDs`, plus the `IsTorrentClient` /
`IsNZBGetClient` / `ProtocolForClient` helpers that decide protocol and
semantics. Every client type must appear here. Plus the client package itself,
under `internal/downloader/<name>/`.

**Optional, and currently partial.** Do not assume these cover every client,
because they do not:

- `internal/downloader/pathcheck.go` carries path visibility. Only qBittorrent,
  NZBGet and rTorrent implement it; the rest fall through.
- `internal/downloader/health.go` carries health probing. It runs for every
  client, but a type with no path visibility check reports unknown, not OK.

Grep for `qbittorrent` to see the fullest set of sites, since it is the one
client wired into all of them.

### An indexer

Indexers live under `internal/indexer/`. Most are Newznab or Torznab compatible
and go through `internal/indexer/newznab/`, so a genuinely new protocol is rare.
Check whether your target speaks one of those first.

### In all three cases

Outbound HTTP must go through the SSRF guard. Use
`httpsec.ValidateOutboundURL` with the policy that matches your source:
`PolicyService` for service URLs an admin types into settings, `PolicyStrict`
for anything derived from data you did not type in yourself. See
`internal/httpsec/ssrf.go` for what each policy allows and why.

## Changelog — add a fragment, don't edit CHANGELOG.md

Editing the single `CHANGELOG.md` in every PR causes constant merge conflicts.
Instead, drop a small fragment under [`changelog.d/`](changelog.d/) and leave
`CHANGELOG.md` alone — a maintainer assembles fragments at release time. One
fragment per PR; format and examples are in
[`changelog.d/README.md`](changelog.d/README.md). Preview with `make changelog`.

## Pull request flow

1. Fork the repo.
2. Create a feature branch (`git checkout -b feature/x` or `fix/NN-description` for issue links).
3. Make the change. Keep the diff narrow — bug fixes don't need surrounding cleanup; one-shot operations don't need helpers. Commit with `git commit -s` — see [Sign your work](#sign-your-work-dco).
4. Add or adjust tests. Backend: follow the `internal/api/*_test.go` pattern (in-memory SQLite via `db.OpenMemory`, `httptest` handlers). Frontend: `vitest` + `@testing-library/react` with `jsdom`.
5. Run the full local check suite above — every item must pass.
6. Open a PR. Tie it to the tracking issue with `Closes #NN` in the body when applicable.

## Release cadence

Fixes are batched into a weekly release. Security and data loss fixes can ship at once.

A `v*` tag publishes the release and deploys production in one run, so the code has to pass the automated UX tests before it is tagged. The rule:

- The `ux-tests` workflow (`.github/workflows/ux-tests.yml`) must have a green run on the exact commit being tagged, on `main`. A red or missing run blocks the tag.
- The `Database upgrade` workflow (`.github/workflows/db-upgrade.yml`, `make upgrade-test`) must also be green on that commit. It runs on every push to `main`. The UX tests start from a fresh database, so they do not cover an upgrade from an older release.
- A single failing test can be waived only by naming the test and the reason in the release notes.
- Fixes are still batched weekly. Security and data loss fixes can still ship at once, and they need the green run too.
- The `development` branch still deploys a preview you can look around in. There is no waiting period on it.
- The tests do not judge visual design or wording. A change that needs a human eye still needs one, and the person making the change is the one to give it.

Nothing in CI stops the tag push itself, and `ux-tests` is not a required check on pull requests. The gate is the maintainer's rule.

## UX tests

`tests/ux` holds browser tests (Playwright) that boot the real binary on a throwaway database and click through it, with a mock indexer and a mock download client so nothing touches the network. Today they visit every route of the app in its default view, as an administrator and as a requester, at two setups (a 390 pixel phone in the light theme and a 1440 pixel desktop in the dark theme). On each route they check that the page renders and fits the screen, passes an accessibility scan, has controls big enough to touch (phone), and can be walked by keyboard (desktop). Two flows are covered end to end: first run setup, and searching then grabbing a release. Dialogs, the other Settings tabs and most other flows are not covered yet.

```bash
make ux-test                                   # build, then run everything in the Playwright container (needs Docker)
make ux-test SPEC=specs/first-run.spec.ts      # one spec file
make ux-test SPEC='-g "search"'                # tests whose title matches
```

The report, traces and the screenshots and videos of failed tests land in `tests/ux/.out/` (`npx playwright show-report .out/report` from `tests/ux` if you have Node, or open `.out/report/index.html`). To add a spec, copy `tests/ux/specs/first-run.spec.ts`, pick a scenario (`empty`, `populated` or `with-clients`) with `test.use`, and use the helpers in `tests/ux/lib`. The rules and the helper list are in [tests/ux/README.md](tests/ux/README.md).

A change to the web app or the API that breaks a spec fails the `ux-tests` workflow on its pull request. If a test finds a real defect you are not fixing in the same change, mark that one test `test.fixme('reason, #issue')`; do not loosen the check.

## Discord posts

Two posts to `#releases` ask users to try changes. `tools/discordposts` builds both from the changelog, using the same `DISCORD_RELEASE_WEBHOOK` secret as the release announcement, and nothing in them can ping anyone.

| Post | When | Source | Turn off with the repository variable |
|------|------|--------|----------------------------------------|
| Fixed, please try it | after the announcement of each `v*` tag | the `### Fixed` entries of that version in `CHANGELOG.md`, with the people each one thanks | `DISCORD_FIXED_POST=off` |
| Coming next, please help test | Wednesdays (`discord-posts.yml`) | `changelog.d/` on `main`: only fragments that carry the marker below, merged in the week up to the latest Wednesday slot | `DISCORD_PREVIEW_POST=off` |

Both leave out dependency bumps and work on the project itself. The bold title of an entry is what gets posted, so write it to read on its own, and thank people with `Thanks @handle`.

The weekly post is opt in. A fragment is previewed only when it has this line on its own:

```
<!-- discord-preview -->
```

Security fixes must never carry it: the post names the change before there is a release, and nothing can tell a security fix from any other by its words. The marker covers every bullet in the fragment, so a fragment that carries it must contain no security bullet anywhere, in any section. Fragments that mention a pull request or issue already named in `CHANGELOG.md` are skipped, and `### Docs` and `### Security` entries are never listed. A scheduled run lists the fragments merged between the previous Wednesday slot and its own, so each is listed exactly once even when GitHub starts the run late. A week whose run was skipped, failed or switched off is not made up later. A manual run that is not a dry run also lists what merged since the latest slot, so the next scheduled run can list it again. The post says nothing when nothing qualifies. The fixed post reads the released `### Fixed` section, so it needs no marker. Re-running the tag workflow posts it again.

To see a message without sending it, run `go run ./tools/discordposts -post preview` (or `-post fixed -version vX.Y.Z`), or run the Discord posts workflow by hand with `dry_run` left ticked.

## Follow up fixes and untried features

If a pull request is the second or a later fix for the same issue, say why the first one missed it and add the test that would have caught it.

A feature that has not been tried on a real library goes behind a setting that is off by default, or waits.

## Claiming an issue

Comment on the issue to say you are working on it. A maintainer will assign it to you; people without triage rights cannot self-assign, so the comment is the request. Search open issues and open PRs for the same thing first, so two people do not build it twice.

A claim with no PR, comment or commit for 14 days gets one nudge. If there is still nothing after another 14 days, a maintainer unassigns it and says so on the issue, and the work is open to anyone again. That is not a penalty, plans change and it keeps issues from sitting reserved.

Your PR branch is yours; maintainers only merge main into it. If a PR stays idle past a deadline stated on it, a maintainer may take it over and will say so on the PR. For anything large or design heavy, open or comment on the issue before writing code, as the README asks.

## Commit messages

Follows [Conventional Commits](https://www.conventionalcommits.org/) loosely. Recent examples from the repo:

- `feat(release): cross-platform binaries via GoReleaser`
- `feat: metadata language filter (#14)`
- `fix: author delete can sweep files (#15)`
- `chore(deploy): promote bindery to 1.56.0 [skip ci]`
- `docs: add roadmap (multi-user, SSO, external DB)`

The `[skip ci]` trailer is reserved for bot deploy-commits — human commits should always go through CI.

## Sign your work (DCO)

Bindery uses the [Developer Certificate of Origin](DCO) — the same lightweight
mechanism the Linux kernel uses. There is no CLA to sign and no form to fill in.

Add a `Signed-off-by` trailer to every commit:

```bash
git commit -s -m "fix: honour skipPartBooks during author sync"
```

That appends one line, using your `git config` name and email:

```
Signed-off-by: Your Name <you@example.com>
```

By adding it you certify the statements in [DCO](DCO): that you wrote the
change, or that you have the right to submit someone else's work under this
project's licence. It is an assertion about provenance — it transfers nothing
and gives the maintainers no rights beyond the licence below.

Contributions are accepted under the project's [MIT licence](LICENSE), the same
licence Bindery ships under. Nothing you contribute is relicensed out from under
you.

The `DCO / Sign-off` check enforces this on every PR. If it fails:

```bash
git commit -s --amend --no-edit    # one commit
git rebase --signoff origin/main   # several
git push --force-with-lease
```

The trailer has to match the commit author, so if `git config user.email` and
your commits disagree, fix the config first. Merge commits, bot commits, and
anything authored before 2026-08-20 are exempt.

## Reporting security issues

Do **not** open a public issue for security vulnerabilities. The preferred channel is a [GitHub Security Advisory](https://github.com/vavallee/bindery/security/advisories/new) — it creates a private thread with the maintainers. Full disclosure policy, scope, and timelines live in [SECURITY.md](SECURITY.md).
