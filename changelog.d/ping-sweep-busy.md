### Fixed
- **Telemetry server cleanup no longer fails with a locked database**. The daily cleanup and the daily summary started at the same moment, so the cleanup could give up and wait another day. No change to the application.
