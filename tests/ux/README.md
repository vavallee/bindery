# UX tests

Browser tests that gate a release. They boot the real Linux binary, with the web build embedded, on a random port and a temporary database, and drive it in Chromium. Nothing reaches the network: the indexer and the download client are mocks in `mocks/`, and the browser refuses every request that is not to the instance.

The rule they back is in [CONTRIBUTING.md](../../CONTRIBUTING.md#release-cadence): before a `v*` tag, the `ux-tests` workflow has a green run on that commit.

They do not judge visual design or wording. They find a page that does not render, scrolls sideways, fails an accessibility scan, cannot be used by keyboard or on a phone, logs a console error, or calls the server wrong. A change that needs a human eye still needs one.

## Run

You need Docker, Go, and Node for the web build. From the repository root:

```bash
make ux-test                                   # everything
make ux-test SPEC=specs/search-grab.spec.ts    # one file
make ux-test SPEC='-g "keyboard"'              # titles that match
```

`make ux-test` builds the web app and two binaries into `.out/bin` (`bindery` and `seed`), builds the image from `Dockerfile` (the Playwright image `tools/screenshots` uses, pinned by digest), and runs `run.sh` in it with the repository mounted. The container is `docker run --rm` with no restart policy. About 180 tests (3 skipped as known defects) take around five and a half minutes on a laptop.

Keep three version numbers together: the tag in `Dockerfile`, `@playwright/test` in `package.json`, and `playwright` in `tools/screenshots/package.json`. A browser from one version does not run under the library from another.

## Debug a failure

Output goes to `tests/ux/.out/` (ignored by git):

| Path | What |
|------|------|
| `report/index.html` | the HTML report; open it in any browser |
| `results/<test>/trace.zip` | a trace, written on the first retry (CI retries once, local runs do not) |
| `results/<test>/test-failed-1.png`, `video.webm` | screenshot and video of a failed test only |
| `results/<test>/error-context.md` | the page's accessibility tree at the failure |

A failed test also has `bindery.log` attached: what the binary printed.

To get a trace for a local failure, run that one test with `SPEC='specs/x.spec.ts --trace on'`, then open `.out/results/<test>/trace.zip` at <https://trace.playwright.dev> (the file stays in your browser) or with `npx playwright show-trace` on a machine that has Node.

## Write a spec

```ts
import { test, expect, gotoApp, assertNoHorizontalScroll, assertA11y } from '../lib/index.ts'

test.use({ scenario: 'populated' })        // 'empty' | 'populated' | 'with-clients'

test('the queue lists what is downloading', async ({ appPage, instance }) => {
  await gotoApp(appPage, '/queue')
  await expect(appPage.getByText('Wind and Truth')).toBeVisible()
  await assertA11y(appPage)
})
```

Every test gets its own instance, so a test may change anything and no test sees another's changes. Booting one costs about half a second.

### Scenarios

| Scenario | Contents |
|----------|----------|
| `empty` | A fresh install. No account, so every address goes to first run setup. No author, indexer or download client. |
| `populated` | The seed in `seed/main.go`. 11 authors and 25 books, an admin (`instance.admin`) and a requester (`instance.requester`) with one pending request. No indexer and no download client. |
| `with-clients` | `populated`, plus a Torznab indexer and a qBittorrent client pointed at the mocks (`instance.torznab`, `instance.qbittorrent`). |

What `populated` holds, by what a spec might need (the names are the keys of `instance.manifest.authors`, `.books` and `.series`):

- Authors: with and without a biography and photo (`Brandon Sanderson` has both, `Becky Chambers` neither), monitored and not (`Ursula K. Le Guin`, `Octavia E. Butler`), a romanized name (`Haruki Murakami`, with `村上春樹` as the disambiguation), a non ASCII name (`Фёдор Достоевский`), diacritics (`Gabriel García Márquez`), and a 70 character name.
- Books: wanted, downloading (`Wind and Truth`, `Going Postal`: wanted with a download in flight), imported, skipped (`The Left Hand of Darkness`), excluded (`The Obelisk Gate`), monitored and unmonitored. Ebook only (`Guards! Guards!`), audiobook only (`Mort`), both (`Oathbringer`), neither (`Emma`). The files are real, under `instance.manifest.files[title]`.
- A series with a gap (`The Stormlight Archive`: 1, 2, 3 and 5), one with a long run (`Discworld`).
- The queue has five rows (downloading, grabbed, failed, blocked), history has seven events, and the calendar has releases from 12 days ago to 35 days ahead. Dates are offsets from `instance.now`, never fixed days.
- A title with a colon (`Mistborn: The Final Empire`) and a 150 character title.

To add a fixture, edit `seed/main.go` (the `library` table, `queue`, `historyRows`), keep it deterministic, and extend `seed/main_test.go` if it adds a case the specs rely on. `go test ./tests/ux/seed/` runs the seeder test.

To add a scenario: add it to the `Scenario` type in `lib/instance.ts`, to `Seed` in `seed/main.go`, and say what it holds in the table above.

### Mocks

`mocks/torznab.ts` answers `t=caps`, `t=search` and `t=book`. For a book in its `CATALOGUE` it returns three releases whatever the query: the correct one, one by `WRONG_AUTHOR`, and one with `NARRATOR` credited where the author belongs. Every link is a magnet. `instance.torznab.requests` lists what the app asked.

`mocks/qbittorrent.ts` keeps torrents in memory. A torrent added through it sits at 40 percent. `instance.qbittorrent.complete(hash)` writes an 8 KiB file (the importer rejects ebooks under 4096 bytes) and marks it seeding, so Bindery can import it. `instance.qbittorrent.torrents` is the map.

### Helpers

All are exported from `lib/index.ts`.

| Export | What it does |
|--------|--------------|
| `test`, `expect` | Playwright's, extended. Options: `scenario` (default `populated`), `user` (`admin` default, `requester`, `anonymous`), `theme` (`light` default, `dark`). Fixtures: `appPage`, `instance`, `guard`. |
| `appPage` | The page to drive: signed in as `user`, themed, and guarded. |
| `guard` | Fails the test at its end on: any `console.error`, uncaught exception, failed request, 4xx or 5xx response, or request to a host that is not the instance. External requests are also blocked. Expect an error on purpose with `guard.allowResponse({ reason, status?, url?, method? })` `guard.allowConsole({ reason, message })`, or `guard.allowRequestFailed({ reason, url?, method?, error? })` for a dropped connection (`route.abort()`, `setOffline`). A reason is required. |
| `instance` | `baseURL`, `now`, `manifest`, `admin`, `requester`, `torznab`, `qbittorrent`, `dir`, `log()`. |
| `gotoApp(page, path)` | Open a route and wait until the shell, the network and the fonts have settled. |
| `signOut(page)` | Sign out through the account menu (wide) or the hamburger menu (narrow). |
| `assertNoHorizontalScroll(page)` | Fails when the document is wider than the window, and names the widest elements. |
| `assertA11y(page, { include?, exclude?, impacts? })` | axe scan, WCAG 2.0 to 2.2 A and AA plus best practices. Fails on `serious` and `critical` unless `a11y-allowlist.json` excuses it. |
| `assertTouchTargets(page, { within?, min? })` | WCAG 2.2 criterion 2.5.8: controls at least 24 by 24 CSS pixels, with the inline, spacing and hidden exceptions. Measures the area that answers a tap (labels and `::before` hit areas count). Use it with `hasTouch: true, isMobile: true` so the app's coarse pointer sizing applies. |
| `tabThroughPage(page, { max? })` | Tabs through the page and fails on a stop with no outline or shadow, a control the keyboard cannot reach, or a focus trap. Returns the stops. |
| `viewports`, `viewport(name)`, `themes` | The five sizes (`phone-small` 360x740, `phone` 390x844, `tablet` 768x1024, `laptop` 1280x800, `desktop` 1440x900) and `light`, `dark`. |
| `loadAllowlist()` | Reads and validates `a11y-allowlist.json`. |
| `startInstance(scenario)` | What the fixture calls. Use it only for a test that needs two instances. |

The app picks its theme from `localStorage` key `bindery.theme`, falling back to the OS colour scheme. The `theme` option sets both.

### The allowlist

`a11y-allowlist.json` lists accessibility findings the gate lets through:

```json
{ "entries": [ { "rule": "color-contrast", "route": "^/queue$", "selector": ".status-pill", "reason": "needs a new accent colour", "issue": 1234 } ] }
```

`rule`, `reason` and `issue` are required, and an entry that lacks one makes every accessibility check fail. `route` (a regular expression on the path) and `selector` (text in the node's selector) narrow it. Delete the entry when the issue closes.

## Rules

1. No fixed sleeps. Use Playwright's auto waiting, `expect(...).toBeVisible()`, `expect.poll`. `gotoApp` waits for the network to go quiet on first load.
2. Each test is independent. Do not rely on another test having run, and do not share state between tests.
3. Nothing reaches the network. If a flow needs a host, mock it in `mocks/`.
4. Do not weaken a check to make a test pass. If it finds a real defect, mark that one case `test.fixme('reason, #issue')` and file the issue.
5. A new page or route goes in the lists in `specs/routes.spec.ts`, and every check covers it.
6. Name what you assert after what a person would see, not how it is built.

## What this cannot show

The touch target check runs on phone viewports only (the routes spec uses 390 pixels), not on tablet or desktop. It follows WCAG 2.5.8 literally, so a control smaller than 24 by 24 CSS pixels passes in two cases: its tap area is bigger than it looks (the app's `touch-target` class grows it to 44 pixels on a coarse pointer, and a label around a checkbox counts), or no other control is within 12 pixels of its centre (the spacing exception). A lone 10 pixel button with space around it therefore passes; two small controls close together fail, which is how it found #4782.

It does not cover an upgrade from an older release: every scenario starts from a fresh database. The `Database upgrade` workflow does that.

It cannot say a screen reader reads a page well: axe finds missing names and roles, not a confusing order. It runs in Chromium only, with emulated touch, not on a phone. It does not see a design that looks wrong, or text that reads badly. Look at those yourself.
