### Changed
- **Webhooks are sent in the background and retried** (#4059). A slow or unreachable target no longer holds up imports or the other targets. A failed send is retried over about seven hours before Bindery gives up, and queued events survive a restart.

### Added
- **Webhook delivery log in the API** (#4059). Admins can see what was sent, what failed and why at `GET /api/v1/notification/deliveries`. It never holds webhook URLs or headers, and rows are kept for 30 days.
