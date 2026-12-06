### Changed
- **Source files have a size limit in CI** (#4290). Internal only, nothing changes in the app. A hand-written Go or TypeScript file over 1,500 lines now fails the lint check and one over 1,200 gets a warning. The 19 files already past the limit are listed with their current size as a ceiling, so they can shrink but not grow.
