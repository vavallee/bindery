### Added
- **API to change the metadata provider of many authors** (#4231). `POST /api/v1/author/bulk-relink` looks the authors up in the background. It links only authors that have no provider link yet and exactly one match by name, and lists the rest for you to check. Books, files and monitoring settings are kept.
