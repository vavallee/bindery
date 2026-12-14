### Fixed
- **A passing indexer Test now clears the old search error** (#4449). The
  Dashboard health list told you to Test a failing indexer, but a passing Test
  left the error there until the next search. Testing a saved indexer now clears
  it, as long as the test search answers too. Testing edited values that you have
  not saved changes nothing, and a rate limit cooldown still runs its course.
  Thanks @johnschult for the report.
