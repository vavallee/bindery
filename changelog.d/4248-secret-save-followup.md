### Fixed
- **Testing a typed token no longer replaces the saved one** (#4248). Clicking Test or Clear beside the Hardcover token used to save whatever was in the box first, so a wrong string replaced a working token and paused Hardcover. Test now tries the typed token without storing it, and a token that fails stays unsaved until you press Enter. Test connection on the Calibre tab treats the plugin API key the same way, and waits for a URL or path that is still saving.
- **A saved Google Books key can be removed** (#4248). The API Keys tab now says whether a key is saved and has a Clear button.
- **A failed save keeps what you typed** (#4248). A naming template, folder path or other text field that fails to save stays in the box, marked unsaved. Press Enter to try again or Esc to go back.
- **Clear and Reset to default confirm** (#4248). Both now show the same short message as every other save.
