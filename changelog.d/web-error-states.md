<!-- discord-preview -->
### Fixed
- **A failed page load no longer looks like an empty library** (#4807, #4809). When the server errored or the connection dropped, Authors, Books, Wanted, Queue, Calendar and Discover showed their normal "nothing here yet" state, and Users and Requests printed only a bare server message. Each now says the page could not be loaded, shows the reason and offers Retry.
- **A request that never answers now ends with a message** (#4810). Requests give up after 30 seconds for reads and 2 minutes for writes, and say that Bindery did not answer. Searches, folder scans, imports, backups and bulk actions wait up to 10 minutes.
- **Offline reads as offline** (#4812). Saving with no connection now says you appear to be offline instead of "Failed to fetch", a strip at the top of the page shows while the browser has no network, and a page whose code cannot be downloaded offline shows a reload prompt instead of a blank screen.
- **Sign in says when your session ended** (#4811). After a session expires, the sign in page now says you were signed out, and the address stays plain /login. Unsaved drafts are still cleared on sign out, as before.
