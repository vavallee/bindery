### Fixed
- **A long author name no longer stretches the book page sideways** (#4813). A name with no spaces in it made the book page wider than a phone screen; it now wraps like it already did on the author page.
- **The Dashboard no longer jumps while it loads** (#4814). The health list pushed everything under it down by its own height when it arrived. The page now shows a one line placeholder for it and draws the rest once it has answered.
- **Upload EPUB buttons and author links on the Wanted page are big enough to tap** (#4782). Both are at least 24 pixels tall now, the WCAG 2.2 minimum for a target.
- **Settings, Import no longer opens on a red Hardcover error on a fresh install** (#4792). With no Hardcover token saved, Bindery skips asking for your lists and shows a plain prompt to add a token.
- **Choosing a Client Type in the Add download client form keeps the Name you typed** (#4791). The Name follows the type only while it is empty or still the previous type's default.
