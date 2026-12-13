### Fixed
- **A slow primary metadata provider keeps its search results** (#4441). Searching for books or authors now gives the primary provider 20 seconds instead of 8, so a BnF answer that takes 9 seconds is no longer thrown away. Other providers still get 8 seconds. Thanks to @gogui63 for the report.
