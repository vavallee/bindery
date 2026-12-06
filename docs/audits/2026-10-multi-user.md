# Multi user review, October 2026

A deliberate pass over multi user support ([#3552](https://github.com/vavallee/bindery/issues/3552)), looking for missing separation between accounts and for collisions when two accounts want the same thing. Until then problems had mostly been found one at a time by users. The review started on `main` at `5626981d`.

The model that came out of it is in [multi-user.md](../multi-user.md#the-supported-model).

## Security findings

Reported and fixed privately, then published as advisories.

| Advisory | Summary | Fixed in |
|----------|---------|----------|
| [GHSA-fcvw-4554-8wj2](https://github.com/vavallee/bindery/security/advisories/GHSA-fcvw-4554-8wj2) | Users could change or delete rows with no owner, including other users' books beneath them | v1.46.2 |
| [GHSA-gx4p-6c88-fq6w](https://github.com/vavallee/bindery/security/advisories/GHSA-gx4p-6c88-fq6w) | A download with no book could be imported into another user's book | v1.46.2 |
| [GHSA-667m-6xj7-wp38](https://github.com/vavallee/bindery/security/advisories/GHSA-667m-6xj7-wp38) | Exposure through history of deleted books, Refresh all and recommendations | v1.46.2 |
| [GHSA-grj3-7cw2-c9rm](https://github.com/vavallee/bindery/security/advisories/GHSA-grj3-7cw2-c9rm) | Minor disclosures in audiobook zips, a download client address and an import error | v1.46.2 |
| [GHSA-q8wp-7gh7-4873](https://github.com/vavallee/bindery/security/advisories/GHSA-q8wp-7gh7-4873) | Exposure through the excluded books list, duplicate review, author series and author level changes | v1.46.3 |

## Other findings

| Issue | Finding | Fixed in |
|-------|---------|----------|
| [#3555](https://github.com/vavallee/bindery/issues/3555) | Two accounts could not follow the same author | v1.50.0 |
| [#3556](https://github.com/vavallee/bindery/issues/3556) | An ebook import could land inside another book's audiobook folder | v1.46.2, v1.46.4 |
| [#3557](https://github.com/vavallee/bindery/issues/3557) | Add Book and Add Author ignored authors added by another account | v1.48.0 |
| [#3558](https://github.com/vavallee/bindery/issues/3558) | Purging a user deleted shared profiles and root folders | v1.48.0 |
| [#3559](https://github.com/vavallee/bindery/issues/3559) | Purging a user deleted other accounts' books | v1.49.0 |
| [#3560](https://github.com/vavallee/bindery/issues/3560) | A second import to a taken path stayed blocked | v1.46.3 |
| [#3561](https://github.com/vavallee/bindery/issues/3561) | Deleting a book with its files could leave the ebook behind | v1.49.0 |
| [#3562](https://github.com/vavallee/bindery/issues/3562) | A flat drop folder overwrote a same named file | v1.49.0 |
| [#3563](https://github.com/vavallee/bindery/issues/3563) | A blocklist entry for one book blocked the release for every book | v1.46.4 |
| [#3564](https://github.com/vavallee/bindery/issues/3564) | Automatic search gave up when another book held the best release | v1.46.4 |
| [#3565](https://github.com/vavallee/bindery/issues/3565) | A merge could drop a pen name without saying so | v1.49.0. The merge now says so; alias names stay unique |
| [#3566](https://github.com/vavallee/bindery/issues/3566) | Nightly recommendations only refreshed one account | v1.48.0 |
| [#3567](https://github.com/vavallee/bindery/issues/3567) | The docs on deleting a user were wrong | Docs only |
| [#3599](https://github.com/vavallee/bindery/issues/3599) | Reorganize could move an ebook into another book's folder | v1.46.4 |
| [#4090](https://github.com/vavallee/bindery/issues/4090) | A book an admin added from Discover had no owner | v1.54.0 |

## Kept as design

| Behaviour | Reason |
|-----------|--------|
| Separation is opt in | A shared library is a supported setup. Bindery warns at startup when there is more than one account with separation off |
| Admins see every library | Admins can already manage every row |
| Rows with no owner are visible to all | They are the shared library. Only admins change them |
| A book exists once for the instance | One record and one set of files for each work |
| Indexers, clients, profiles, root folders, settings and integrations are instance wide | They configure one server |
| No per user root folders | Not planned ([#1220](https://github.com/vavallee/bindery/issues/1220)) |

## Rechecked in December 2026

On `main` at `0ff4eb5b` (v1.54.1), a test instance with `BINDERY_ENFORCE_TENANCY` on was given one account's author, book, file, series, alias, download, history entry and pending release. A second `user` account then read the main API list and item routes and OPDS, and tried the item and bulk changes. No response showed the first account's data, and none of its rows were changed or removed. Admin only routes that were tried answered 403.

This was a spot check with seeded rows, not a proof that every route and parameter was tried. It did not exercise imports, background jobs or a real download client.
