### Fixed
- **The author list CSV import runs in the background** (#4427). A long list no longer stops part way when your browser or reverse proxy gives up waiting: the Import page shows how many rows are done, you can cancel, and you can leave the page and come back for the result. API clients: `POST /api/v1/migrate/csv` now answers 202 at once, and the result comes from `GET` on the same path.
