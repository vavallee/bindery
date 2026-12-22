package indexer

import (
	"strings"

	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/metrics"
)

// Search drop counters (#3455). A drop reason is free text built for a person
// to read, and some of it embeds what an operator typed (a rejected word) or a
// category number. None of that may reach a metric label, so every drop is
// mapped onto a fixed reason code from internal/metrics and anything the
// mapping does not recognise is counted as other.

// Filtered reasons of the relevance stage that are spelled out where they are
// produced. dropReasonCode matches them exactly, so they are constants.
const (
	reasonDifferentAuthor   = "release names a different author for this title"
	reasonSummaryGuide      = "release is a summary or study guide of this book, not the book"
	reasonKeywordsMismatch  = "title/author keywords did not match release name"
	reasonWordsBetween      = "title words appear, but with other words or numbers among them"
	reasonMainTitleOnlyHead = "release carries only the main title"
)

// dropReasonCode maps a stage and the Filtered reason text onto a metrics
// reason code. The result is always in the fixed set of internal/metrics.
func dropReasonCode(stage, reason string) string {
	switch stage {
	case StageUsenetJunk:
		switch reason {
		case reasonRawPosting:
			return metrics.DropReasonRawPosting
		case reasonChapterFragment:
			return metrics.DropReasonChapterFragment
		case reasonLoneAudioPart:
			return metrics.DropReasonAudioPart
		}
	case StageNonBook:
		switch {
		case reason == reasonVideoMarkers:
			return metrics.DropReasonVideoMarkers
		case reason == reasonWebRipTag:
			return metrics.DropReasonWebRipTag
		case strings.HasPrefix(reason, reasonNonBookCategoryPrefix):
			return metrics.DropReasonNonBookCategory
		}
	case StageRelevance:
		switch {
		case reason == reasonKeywordsMismatch:
			return metrics.DropReasonKeywordsMismatch
		case reason == reasonWordsBetween:
			return metrics.DropReasonWordsBetween
		case reason == reasonDifferentAuthor:
			return metrics.DropReasonDifferentAuthor
		case reason == reasonSummaryGuide:
			return metrics.DropReasonSummaryGuide
		case strings.HasPrefix(reason, reasonRejectedWordPrefix):
			return metrics.DropReasonRejectedWord
		case reason == reasonAnotherTitle:
			return metrics.DropReasonAnotherTitle
		case reason == reasonLaterNumber:
			return metrics.DropReasonLaterNumber
		case strings.HasPrefix(reason, reasonMainTitleOnlyHead):
			return metrics.DropReasonMainTitleOnly
		case reason == reasonRunsOn:
			return metrics.DropReasonRunsOn
		case reason == reasonSeriesNameOnly:
			return metrics.DropReasonSeriesNameOnly
		}
	}
	return metrics.DropReasonOther
}

// dropTally counts drops per stage and reason code so a search adds each
// counter once instead of once per release.
type dropTally map[[2]string]int

func (t dropTally) add(stage, reason string) { t[[2]string{stage, dropReasonCode(stage, reason)}]++ }

func (t dropTally) flush() {
	for k, n := range t {
		metrics.AddSearchDrops(k[0], k[1], n)
	}
}

// observeDroppedReleases counts the releases a filter stage dropped.
func observeDroppedReleases(dropped []DroppedRelease) {
	if len(dropped) == 0 {
		return
	}
	t := dropTally{}
	for _, d := range dropped {
		t.add(d.Stage, d.Reason)
	}
	t.flush()
}

// observeJunkDrops counts the releases the usenet junk stage dropped.
func observeJunkDrops(dropped []FilterDebug) {
	if len(dropped) == 0 {
		return
	}
	t := dropTally{}
	for _, d := range dropped {
		t.add(StageUsenetJunk, d.Reason)
	}
	t.flush()
}

// ObserveLanguageDrops counts the releases the language filter dropped:
// language_attr when the indexer's language attribute decided it, language_tag
// when the release name did.
func ObserveLanguageDrops(dropped []newznab.SearchResult) {
	var attr, tag int
	for _, r := range dropped {
		if LanguageAttrDropReason(r) != "" {
			attr++
		} else {
			tag++
		}
	}
	metrics.AddSearchDrops(metrics.DropStageLanguage, metrics.DropReasonLanguageAttr, attr)
	metrics.AddSearchDrops(metrics.DropStageLanguage, metrics.DropReasonLanguageTag, tag)
}
