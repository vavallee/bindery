### Changed
- The database tests that run under the race detector in CI are split into three jobs, so adding a database test no longer pushes one job over its 25 minute limit (#4619).
