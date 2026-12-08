package indexer

import (
	"math"
	"sort"
	"strings"

	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
)

// rankResults sorts results in place by a composite score combining format
// quality, edition markers (RETAIL/UNABRIDGED/ABRIDGED), year match against
// the book's release year, grabs, size, and an ISBN exact-match boost. The
// format term follows c.Profile's stored order when the profile has an
// opinion on the media type in question (quality_order.go); the profile is
// compiled once here, not per result.
func rankResults(results []newznab.SearchResult, c MatchCriteria) {
	type scored struct {
		r     newznab.SearchResult
		score float64
	}
	ranks := newProfileRanks(c.Profile)
	items := make([]scored, len(results))
	for i, r := range results {
		items[i] = scored{r, scoreResult(r, c, ranks)}
	}
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].score > items[j].score
	})
	for i, it := range items {
		results[i] = it.r
	}
}

const (
	// flatSizeCapMiB is the total-size cap the flat size bonus has always
	// applied.
	flatSizeCapMiB = 1024.0
	// sizeReferenceMinutes is the book length that cap implies for a typical
	// audiobook: ten hours. With a known runtime the size bonus becomes the
	// release's density scored against this reference, so a ten-hour book
	// keeps exactly the bonus it gets today (#2740).
	sizeReferenceMinutes = 600.0
	// maxGrabCount caps the popularity term. At 100 grabs the bonus reaches
	// about 20 points and stops there, so a release with thousands of grabs
	// cannot outweigh the format it carries (#2740).
	maxGrabCount = 100
	// maxSeedersCredit caps the seeders term the same way (#3953).
	maxSeedersCredit = 25
)

// scoreResult computes the composite ranking score for a single result.
// Higher is better. ranks is c.Profile compiled by rankResults; nil means no
// profile.
//
// Two terms are weighted by the book rather than hardcoded (#2740). The size
// bonus is normalised by the book's runtime when that runtime is known, so a
// long audiobook is not rewarded for being long, and the grabs bonus is
// capped, so a very popular release cannot outweigh the format it is. Both
// changes are deliberate edits to the existing weights, not a new scoring
// framework: no setting turns them on, and a book with no stored runtime
// scores exactly as it did before.
func scoreResult(r newznab.SearchResult, c MatchCriteria, ranks *profileRanks) float64 {
	p := ParseRelease(r.Title)

	quality := p.Format
	if quality == "" {
		quality = detectQuality(r.Title)
	}

	// Format term. When the search names a media type and the profile has an
	// opinion on it, the release scores by its best ticked token in the
	// profile's order, judged over every token in the title so "azw3 epub"
	// ranks by azw3 although ParseRelease reduces it to epub. Otherwise the
	// built in QualityRank applies exactly as it did before #2733.
	//
	// A search with no media type takes the QualityRank path even when a
	// profile is present, because a profile's ranks only compare inside one
	// list: an ebook list of 12 entries scores up to 12 while an audiobook
	// list of 5 scores up to 5. Every score in one search must be on one
	// scale, and the only criteria built without a media type today (free
	// text SearchQuery) carries no profile anyway.
	var score float64
	if c.MediaType != "" && ranks.hasOpinion(c.MediaType) {
		score = float64(ranks.formatScore(ReleaseFormats(r.Title), c.MediaType)) * 100
	} else {
		score = float64(models.QualityRank[quality]) * 100
	}

	// Media-type mismatch penalty. An ebook grab returning an audiobook
	// format (or vice-versa) is almost certainly the wrong kind of release
	// — knock it way down so correct-type results with weaker quality still
	// win. Neutral (unknown) formats aren't penalised either way.
	if c.MediaType != "" && quality != "unknown" {
		if c.MediaType == models.MediaTypeAudiobook && !IsAudiobookFormat(quality) {
			score -= 500
		}
		if c.MediaType == models.MediaTypeEbook && IsAudiobookFormat(quality) {
			score -= 500
		}
	}

	// Language term (#4130): the positive half of the profile's language
	// filter. Zero unless the profile restricts languages.
	score += languageScore(r.Title, p.ISBN, c)

	switch {
	case p.Retail:
		score += 50
	case p.Unabridged:
		score += 30
	case p.Abridged:
		score -= 50
	}

	// Narrator and edition preferences (#1358). Both are off unless the
	// profile sets them, and then apply to audiobook searches only, so an
	// install that set nothing ranks exactly as before.
	if c.Profile != nil && c.MediaType == models.MediaTypeAudiobook &&
		(c.Profile.EditionPreference != "" || len(c.Profile.PreferredNarrators) > 0) {
		n := c.ReleaseNarration(r.Title)
		score += EditionTypeScore(c.Profile.EditionPreference, n.EditionType)
		score += NarratorScore(c.Profile.PreferredNarrators, n.Narrators)
	}

	if c.Year > 0 && p.Year > 0 {
		diff := c.Year - p.Year
		if diff < 0 {
			diff = -diff
		}
		switch {
		case diff == 0:
			score += 20
		case diff <= 2:
			score += 10
		case diff <= 5:
			score += 5
		default:
			score -= 5
		}
	}

	// The popularity bonus is capped. log10(grabs+1)*10 is unbounded, so
	// without a ceiling a release with a few thousand grabs can carry more
	// points than the format and size terms together; at 100 grabs the bonus
	// reaches about 20 points and stops there (#2740).
	if r.Grabs > 0 {
		grabs := r.Grabs
		if grabs > maxGrabCount {
			grabs = maxGrabCount
		}
		score += math.Log10(float64(grabs+1)) * 10
	}

	// Seeders term (#3953), torrents only. A small capped tie-breaker, never
	// enough to outrank a quality step (100 points): a swarm of 25 or more
	// adds about 14, a lone seeder about 3. A count the indexer reported as 0
	// costs 10, so a dead torrent sorts below one whose count is unknown, and
	// an unreported count adds nothing either way. Usenet carries no count.
	if r.Protocol != "usenet" && r.Seeders != nil {
		if *r.Seeders <= 0 {
			score -= 10
		} else {
			seeders := *r.Seeders
			if seeders > maxSeedersCredit {
				seeders = maxSeedersCredit
			}
			score += math.Log10(float64(seeders+1)) * 10
		}
	}

	// Size term. Total size rewards a long book for being long, so when the
	// book's runtime is known an audio release is scored by its density in
	// MiB per minute instead, at the points-per-MiB the flat term used for a
	// ten-hour book and capped where that term's 1024 MiB cap lands. A
	// ten-hour book therefore scores exactly what it did, and a shorter or
	// longer one no longer gains or loses points for its length. An unknown
	// runtime, or a release that is not an audio container, keeps the flat,
	// capped bonus exactly as it was (#2740).
	if r.Size > 0 {
		mb := float64(r.Size) / (1024 * 1024)
		if c.DurationSeconds > 0 && IsAudiobookFormat(quality) {
			density := mb / (float64(c.DurationSeconds) / 60)
			if density > flatSizeCapMiB/sizeReferenceMinutes {
				density = flatSizeCapMiB / sizeReferenceMinutes
			}
			score += density * (sizeReferenceMinutes / 100)
		} else {
			if mb > flatSizeCapMiB {
				mb = flatSizeCapMiB
			}
			score += mb / 100
		}
	}

	if namesLaterVolume(r.Title, c) {
		score -= laterVolumePenalty
	}

	if c.ISBN != "" && p.ISBN != "" && strings.EqualFold(p.ISBN, c.ISBN) {
		score += 200
	}
	// ASIN match is a near-certain identifier for audiobooks.
	if c.ASIN != "" && strings.Contains(strings.ToUpper(r.Title), strings.ToUpper(c.ASIN)) {
		score += 250
	}

	// Indexer priority: each priority point adds directly to the score so a
	// higher-priority indexer wins ties and can outweigh small quality gaps.
	// Default priority is 0, so deployments that never configure it are unaffected.
	score += float64(r.IndexerPriority)

	return score
}

// IsAudiobookFormat reports whether the format token names an audio container.
// Exported so the importer can classify a download's release format without
// keeping its own copy of the token lists (they drifted).
func IsAudiobookFormat(format string) bool {
	switch format {
	case "m4b", "m4a", "mp3", "flac", "ogg":
		return true
	}
	return false
}

// detectQuality scans a result title for known quality keywords and returns
// the best (highest-ranked) match found. Retained as a fallback for
// scoreResult when ParseRelease's word-boundary format detection misses
// (e.g. if a format token is jammed against other text without separators).
func detectQuality(title string) string {
	lower := strings.ToLower(title)
	best := "unknown"
	bestRank := 0
	for q, rank := range models.QualityRank {
		if q == "unknown" {
			continue
		}
		if strings.Contains(lower, q) {
			if rank > bestRank {
				bestRank = rank
				best = q
			}
		}
	}
	return best
}
