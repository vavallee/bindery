### Fixed
- **Large Goodreads and author list CSV imports** (#4403). Bindery no longer drops the answer when resolving the rows takes longer than its 120 s write timeout. A browser or reverse proxy with a shorter time limit of its own can still give up first. Thanks to @RyoKusnadi for the fix and @erikt311 for the report.
