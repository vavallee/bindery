package metadata

import "time"

// Per-provider deadlines of a merged book or author search. The providers are
// asked in parallel, so the longest one bounds the search: well inside the
// server's 120 second WriteTimeout, also for an author relink, which tries up
// to four spellings in one request. They are variables so tests can shorten
// them.
var (
	// searchProviderTimeout bounds a fallback provider, so one slow source
	// can't stall the whole request.
	searchProviderTimeout = 8 * time.Second
	// primarySearchTimeout bounds the primary provider. Its results matter
	// most, and losing them also blocks binding (SearchOutcome.SafeToBind),
	// so it is worth waiting longer: BnF often answers in 5 to 9 seconds and
	// BNE in up to 7, and each allows itself 20 per request (#4441).
	primarySearchTimeout = 20 * time.Second
)

// searchDeadline is how long one provider may take in a merged search.
func searchDeadline(primary bool) time.Duration {
	if primary {
		return primarySearchTimeout
	}
	return searchProviderTimeout
}
