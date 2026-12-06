### Fixed

- **Databases last opened by some old releases open again** (#4355). Upgrading straight from v0.14.0, v0.19.0 to v0.22.0, v1.0.0 to v1.1.7, v1.2.0, v1.2.2 to v1.2.7 or v1.12.0 to v1.12.3 stopped at startup with `duplicate column name` or `table book_files already exists`. Those releases numbered migrations differently, so one that had already run was run again. Bindery now recognises these databases and continues the upgrade.
