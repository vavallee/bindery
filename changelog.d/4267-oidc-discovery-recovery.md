### Fixed
- Single sign on now recovers by itself when the identity provider could not be reached while Bindery was starting. Discovery is retried in the background, and the login page shows a "Try again" button instead of hiding the provider, so an SSO only install is no longer left with "Contact your administrator for access" until a restart (#4267).
