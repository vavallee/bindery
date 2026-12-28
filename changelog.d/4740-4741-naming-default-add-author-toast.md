### Fixed
- **File Naming no longer calls an unset template an error** (#4740). Leaving a naming template empty uses the built in default, and the field now says so and shows what that default produces, instead of showing a "Required" alert. Clearing a template to go back to the default now saves.
- **Adding an author confirms it** (#4741). A toast names the new author and links straight to them, since the Authors list may not show them.
