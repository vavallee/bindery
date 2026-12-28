### Fixed
- **Download client form requires a name and host** (#4739). Saving the add or edit form with either one empty, or with only spaces, now marks the field, explains why, and sends nothing. The server already required both on create. Editing an existing client is stricter in the form than on the server.
- **One missing client warning on Settings, Download Clients** (#4743). The page showed two banners about the missing client, each linking to the page you were on. The setup banner now steps aside there and the remaining warning no longer links to itself.
