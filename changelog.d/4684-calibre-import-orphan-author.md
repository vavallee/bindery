### Fixed
- **Calibre re-imports no longer create orphaned empty authors** (#4684). Re-importing a book already matched by `calibre_id` or `calibre:book:<id>` now keeps its existing author without creating an empty author row for Calibre's first credited author.
