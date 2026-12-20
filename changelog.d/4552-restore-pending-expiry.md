### Fixed
- **Pending restore expiry** (#4552). A staged-restore note dated in the future no longer pushes the expiry out with it, and on network file systems that round modification times the expiry falls back to the staged file's own modification time instead of the note being ignored.
