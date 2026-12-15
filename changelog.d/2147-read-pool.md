### Changed
- **The queue no longer stalls behind a library scan** (#2147). Bindery read and
  wrote its database through one connection, so a queue poll waited for
  whatever write was running. The queue, the failed downloads badge and the
  sign in checks every request makes now read from a separate read only pool,
  while writes stay on a single connection exactly as before. In a benchmark
  with a scan sized write running, a queue poll went from about 85 ms to about
  2 ms. Everything else still reads the old way for now.
