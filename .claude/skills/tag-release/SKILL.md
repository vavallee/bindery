---
name: tag-release
description: Use when cutting a release — composing the `## [vX.Y.Z]` `CHANGELOG.md` section, picking the version bump, walking commits since the last tag, and pushing the tag. Pushing the tag triggers GoReleaser + provenance signing, a public GitHub Release and Discord announcement, and an ArgoCD deploy of the maintainer's instance.
---

# Tag a release

## Scope

This skill drafts the release artifacts **and pushes the tag**. Land the CHANGELOG entry on `main` first, then tag a commit that contains it.

Pushing a `v*` tag runs the whole pipeline. From `.github/workflows/ci.yml`:

- `image`: needs `test`. Docker build/push for linux/amd64 + linux/arm64, including `:latest`. It does not wait for the jobs below, so a tag whose later jobs fail has still moved `:latest`. It does not touch dev: `deploy-dev` runs only for the `development` branch.
- `goreleaser`: needs `test`. Binaries + SBOMs → **public GitHub Release**.
- `predeploy-smoke`: gated on `v*`, needs `image`.
- `deploy-prod`: gated on `v*`, needs `image`, `goreleaser` and `predeploy-smoke`. Sets `image.tag` in `charts/bindery/values.yaml` on `main` to the release version, which the ArgoCD "prod" app syncs. Despite the name this is the maintainer's own instance, not a customer fleet, so a bad deploy is theirs to roll forward.
- `notify-discord`: needs `image` and `goreleaser`. Posts a **public announcement** to the Discord server.

The genuinely outward-facing parts are the GitHub Release and the Discord post: other people download those binaries and read that announcement. The deploy itself is low-stakes. So don't ceremonialise tagging — but do mention any known-unverified fix riding along, since that lands in public release notes.

The deploy bot owns the `chore(deploy): promote bindery to X.Y.Z [skip ci]` commit — never write that by hand.

## Picking the version

SemVer per the CHANGELOG header reference:

| Change shape | Bump |
|--------------|------|
| Backwards-incompatible API/config (env var renamed, removed feature, breaking schema migration) | major |
| New feature, new env var, new endpoint | minor |
| Bug fixes, doc-only updates, security backports | patch |

## Walking the diff

From the previous tag to `HEAD`:

```bash
PREV=$(git describe --tags --abbrev=0)
git log --oneline --no-merges "$PREV"..HEAD
git log "$PREV"..HEAD -- CHANGELOG.md docs/ README.md   # changes already documented
```

Group commits by Conventional Commits type → CHANGELOG sub-heading:

| Commit type | CHANGELOG section |
|-------------|-------------------|
| `feat` | **Added** |
| `perf`, behaviour-changing `chore` | **Changed** |
| `fix` | **Fixed** |
| `docs` (user-facing only) | **Docs** |
| Removals / deprecations | **Removed** |

Skip release-internal commits (`chore(release)`, `chore(deploy)`, `[skip ci]` from bots).

## Maintainer style

Read the most recent two `## [vX.Y.Z]` sections in `CHANGELOG.md` before drafting:

- Long, explanatory bullets — not one-liners. State the *user-visible behaviour change*, then the *why* and the *internal mechanism*. Examples in `CHANGELOG.md` v1.4.0–v1.4.3 are the model.
- Reference PR numbers (`(#NN)`) and `closes #NN` when applicable.
- Code identifiers, env vars, and file paths in backticks. Bold the leading phrase of each bullet.
- Date in `YYYY-MM-DD`, line below the heading.

## Pre-tag checklist

- [ ] CHANGELOG section drafted with the right version, date, and groupings.
- [ ] Every PR merged since `$PREV` is represented (or deliberately skipped — internal-only refactors).
- [ ] Version bump aligns with SemVer rules above (no surprise majors hidden in minor bumps).
- [ ] The Upgrading section of `docs/DEPLOYMENT.md` extended if any breaking-change behaviour shipped.
- [ ] **No upgrade needs operator action first** (rule in `docs/DEPLOYMENT.md`, "What a release asks of you"). Many installs update unattended, so they learn of a required step after the upgrade has run. Check the diff since `$PREV` for each of these: migrations apply on their own; new behaviour that needs a choice ships turned off; a removed or renamed env var or setting still works and logs a warning for at least one release; anything that cannot meet this was called out in its PR, leads the release notes, and leaves data undamaged when the step is skipped. The `Database upgrade` workflow (`.github/workflows/db-upgrade.yml`) already proves migrations apply to an old database; it does not check the other three.
- [ ] CHANGELOG entry is merged to `main` — the release step reads it at the tagged commit and aborts if missing.
- [ ] `main` is green (build, backend suite, frontend) at the commit being tagged.
- [ ] Any known-unverified fix in the release is called out to the maintainer before pushing.
- [ ] **Every reporter and outside contributor behind a fix is credited by name.** Credit was routine through v1.30.2 and then lapsed for five straight releases. Fragments often carry the credit already, so check it survived the rewrite when assembling: the v1.33.1 assembly dropped "Thanks ianepreston for both reproductions" and left the person who reported eight of its ten fixes unnamed. Discord handles are fine; older entries credit cleb, PixieApples, Daize and others who have no GitHub account.
- [ ] **Anything cut from this release is checked against what is still shipping.** For every item deferred during planning, ask whether something in the release depends on it. Deferring a fix is fine; deferring it in the release that ships the feature which needs it is how v1.33.0 shipped #1780's unconditional box-set prune on the ingestion path while leaving series fill unfiltered (#2239).
- [ ] **A fix to shared state or shared data has had its sibling consumers grepped.** #2188 wired supplement ranking into the scan loop's two call sites and missed `LibrarySnapshot.FindExisting`, which consumes the same walk (#2240). Same shape as the #2211/#2216 import break. Find every caller, not just the one in the bug report.
- [ ] **A re-landed revert has been re-tested against whatever changed underneath it.** #2041 was held back by #2093 specifically so it would not ship beside the metadata profile filters. When it re-landed in v1.33.0 its own guardrail tests still passed, but nobody exercised it against those filters, which is exactly where it broke (#2241).
- [ ] **The `ux-tests` workflow has a green run on the exact commit being tagged, on `main`** (`CONTRIBUTING.md`, "Release cadence"). A `v*` tag publishes the release and deploys prod in one run, so anything the browser tests do not cover reaches users first: v1.33.0 drew ten issues within twelve hours. Every push to `main` runs the workflow, so find the run for the commit you will tag with `gh run list --workflow=ux-tests.yml --branch main --commit <sha> --json status,conclusion,url`. Read both fields: the run must be `completed` with conclusion `success`. `in_progress` and `queued` mean wait; `failure`, `cancelled` and `skipped` are red. A newer push to `main` can cancel an older commit's run, and then there is no green run for that commit: tell the maintainer, who starts it from the workflow's manual trigger (an agent must not dispatch it). A red or missing run blocks the tag. The `Database upgrade` workflow must also be green on that commit: `gh run list --workflow=db-upgrade.yml --branch main --commit <sha> --json status,conclusion,url`, same reading. It runs on every push to `main`, and it is the only check that upgrades an old database; the UX tests start from a fresh one, so a migration break is not in their scope. A single failing test may be waived only by naming that test and the reason in the release notes. Fixes are batched weekly; security and data loss fixes can ship at once, and still need the green run. The `development` preview is for looking around and has no waiting period. The tests do not judge visual design or wording, so say so to the maintainer when the release has changes that need a human eye. They cover every route in its default view at two setups, plus first run setup and search then grab; do not describe them as covering more. The `commits` and `prs` skills are unchanged by this rule.

## Tagging

Annotated tag on a commit that contains the CHANGELOG entry, then push:

```bash
git tag -a vX.Y.Z <commit> -m "vX.Y.Z"
git push origin vX.Y.Z
```

Then watch the run — `deploy-prod` and `notify-discord` are the ones that matter:

```bash
gh run list --workflow=ci.yml --limit 3
gh run watch <run-id>
```

If the release fails after `deploy-prod` has already run, fix forward with a patch release; don't delete and re-push the tag.

## Don't

- Don't tag a commit whose CHANGELOG entry isn't merged to `main` — the release step aborts.
- Don't delete or force-move a pushed tag to "fix" a release; cut a patch release instead.
- Don't edit the `charts/bindery/values.yaml` image tag by hand. The deploy bot sets it at each release in a `[skip ci]` commit.
- Don't compose CHANGELOG entries during ordinary feature work — only at release time. The `commits` skill explicitly defers CHANGELOG to this skill.
