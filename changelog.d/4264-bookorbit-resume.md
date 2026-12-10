### Fixed
- **A BookOrbit import stopped by the Hardcover daily quota now continues where it stopped** (#4264). The next import passes over the books the stopped run already brought in, so a library larger than one day's quota finishes over several runs. New, changed and failed books are still imported, and `"full": true` still processes everything. Thanks @ianepreston for the report.
