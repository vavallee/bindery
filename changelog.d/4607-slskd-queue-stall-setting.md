### Added
- **How long a Soulseek download may wait in a peer's queue is now a setting.** Bindery used to cancel a download that had been queued for 30 minutes, even though some peers queue requests for hours. `slskd.queue_stall_minutes` in Settings, Advanced sets the limit from 5 to 1440 minutes, and 30 stays the default.
