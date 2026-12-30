<!-- discord-preview -->
### Fixed
- **Audiobookshelf import no longer treats a companion PDF as an ebook** (#4794). In a library with "Audiobooks only" enabled, an audiobook shipped with a supplementary PDF (or .txt, .rtf, .cbz, .cbr) was imported as both formats and put back on the Wanted list for an ebook nobody requested, and every later import undid a manual fix. Such files beside audio are now left as the audiobook's material; an epub beside the audio still imports as the ebook edition. Books already widened to both keep that media type until it is changed back once. Thanks @TeaRevver.
