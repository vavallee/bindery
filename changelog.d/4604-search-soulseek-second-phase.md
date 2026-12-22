### Changed

Interactive search on the book page and the Search page now shows your indexer results as soon as they are ready instead of waiting for slskd. A line under the results says Soulseek is still being searched, and when slskd answers its results are added below the rows already shown, so nothing moves under your cursor. If slskd fails, a note says so and the indexer results stay. Starting a new search or leaving the page cancels the pending Soulseek search. API clients get the same answer as before unless they send `sources=defer` (see docs/API.md). Reported in #4604.
