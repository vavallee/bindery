### Fixed
- **Capitalised titles are no longer cut short on import** (#4623). A file or folder name such as `BARCHESTER TOWERS - Anthony Trollope` had its first word read as an ASIN and dropped from the title. A word is now an ASIN only if it contains a digit, like `B07X7KKYSC`.
