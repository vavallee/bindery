### Fixed
- **Double spaces in Hardcover author names** (#4454). An author name with a run of spaces, such as `Josh  Silver`, is now stored as `Josh Silver`, so it no longer reaches library folder and file names. Upgrading does not change names already stored, though a relink or a full Audiobookshelf import can. Thanks @ifaizk5 for the fix and @clebcleb for the report.
