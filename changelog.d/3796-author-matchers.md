### Changed
- **Audiobookshelf import is stricter about remembered short author names** (#3796). A link or alias from an earlier import is no longer honoured just because one word of a name is the first letter of the other's, so `John S` is not taken for `John Smith`, nor `R` for `Reid`. The same applies to `J. Rowling` against `J. K. Rowling`, `A. Smith` against `A. B. Smith` and `Л. Толстой` against `Лев Толстой`. Such a name can go to the review queue or become a separate author.

### Fixed
- **An author picked in the Audiobookshelf review queue stays picked** (#3796). The next import kept the choice only when the two names looked alike, so a pen name could become a second author. Your earlier choices count too.
