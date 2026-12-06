### Fixed

- **An import mode of Move is no longer reset when upgrading from v1.9.0.** A change that v1.9.0 had already made was applied a second time, which removed the setting if you had chosen Move again. Other old releases no longer repeat their last database change either.
- **Databases created on v0.9.x that skipped a database change now upgrade.** If you went from v0.9.x straight to a release between v0.16.0 and v1.1.7, current releases stopped at startup with `no such column: ebook_file_path`.
- **Libraries with no user account now upgrade.** A database from v0.5.2 or older, or any older install that never created an account, was refused at startup with a request to create a user that could not be followed. Existing books and authors are kept with no owner, so every account sees them, and first run setup creates the admin as usual. This includes databases left behind by an earlier upgrade attempt that was refused this way.
