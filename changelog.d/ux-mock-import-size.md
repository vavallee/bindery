### Changed
- Internal test tooling only: the mock download client used by the browser tests now writes a file big enough to import, and the browser test harness retries on a new port when another worker takes its port first.
