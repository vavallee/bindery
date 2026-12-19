### Changed
- **The lint check no longer fails green changes on a busy runner.** The
  `golangci-lint` step had a 5 minute limit. Warm it takes under a minute, but
  when many pull requests ran CI at once it passed 5 minutes and reported
  `Timeout exceeded`, so a change with no lint finding failed until someone
  re-ran it. The limit is now 10 minutes, still inside the 15 minute step limit
  that ends a hung run.
