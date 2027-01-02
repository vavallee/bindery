### Fixed
- **The Reorganize preview scaling test no longer fails on a busy build runner.** It now compares the preview's CPU time on a small and a four times larger library instead of timing it against a run without metadata.opf sidecars, so it still catches a per-file database scan without depending on how loaded the machine is. Test only, nothing changes for users. (#4850)
