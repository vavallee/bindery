### Fixed
- **Importing a Calibre library from an SMB share on macOS no longer ends the
  server** (#4515). On macOS, SQLite locks files on SMB and AFP shares with a
  system call the SQLite library we ship cannot make yet, and the attempt took
  the whole process down before the first book. Bindery now detects such a
  share and reads the library without locks, the same way it already reads
  libraries whose write-ahead log cannot be shared, and logs a warning saying
  so. Bindery's own database on such a share now refuses to start with a clear
  message, and a backups folder on one fails with an error, where both would
  have crashed. Not yet confirmed on macOS: we could not run that setup
  ourselves. Thanks bubez81 for the report and the diagnosis.
