### Added
- **Telemetry: live ping counter.** The telemetry server has a token-protected `/api/live` that reports each accepted ping as it arrives: its time, whether the install is new, and the day's running totals. It carries no `install_id`, version, country or IP address.
