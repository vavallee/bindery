### Changed
- **Webhooks are sent in the background and retried** (#4059). A slow or unreachable target no longer holds up imports or the other targets. A failed send is retried over about seven hours before Bindery gives up. Queued events survive a restart, are given up after 24 hours or beyond 500 per target (so a very large burst can drop the oldest ones even for a working target), and are dropped when you turn the target off.

### Added
- **Webhook delivery log in the API** (#4059). Admins can see what was sent, what failed and why at `GET /api/v1/notification/deliveries`. It never holds webhook URLs or headers, and rows are kept for 30 days.
