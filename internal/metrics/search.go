package metrics

import "github.com/prometheus/client_golang/prometheus"

// Search drop metrics (#3455). They answer two questions the app could not
// answer before: how often a search drops a release, and how often a person
// takes one of those drops anyway.
//
// Everything here is a local Prometheus counter. Nothing is sent anywhere.
// Labels come from the fixed sets below, defined as constants in this file and
// enforced by bound(): a stage or reason outside its set is recorded as
// other. Release titles, authors, release names, URLs, indexer names, the
// rejected words an operator typed and the free text of a Filtered reason are
// never label values.

// Drop stages. The first four are the filter stages of a search
// (indexer.StageUsenetJunk and its siblings carry the same strings);
// DropStagePackSpec is the multi book pack check the automatic search runs on
// its decision list.
const (
	DropStageUsenetJunk = "usenet-junk"
	DropStageNonBook    = "non-book"
	DropStageRelevance  = "relevance"
	DropStageLanguage   = "language"
	DropStagePackSpec   = "pack-spec"
)

// Drop reasons. Each stage uses its own subset; any text that matches none of
// them is DropReasonOther (the LabelOther value).
const (
	// usenet-junk
	DropReasonRawPosting      = "raw_posting"
	DropReasonChapterFragment = "chapter_fragment"
	DropReasonAudioPart       = "audio_part"
	// non-book
	DropReasonVideoMarkers    = "video_markers"
	DropReasonWebRipTag       = "web_rip_tag"
	DropReasonNonBookCategory = "non_book_category"
	// relevance
	DropReasonKeywordsMismatch = "keywords_mismatch"
	DropReasonWordsBetween     = "words_between"
	DropReasonDifferentAuthor  = "different_author"
	DropReasonSummaryGuide     = "summary_guide"
	DropReasonRejectedWord     = "rejected_word"
	DropReasonAnotherTitle     = "another_title"
	DropReasonLaterNumber      = "later_number"
	DropReasonMainTitleOnly    = "main_title_only"
	DropReasonRunsOn           = "runs_on"
	DropReasonSeriesNameOnly   = "series_name_only"
	// language
	DropReasonLanguageTag  = "language_tag"
	DropReasonLanguageAttr = "language_attr"
	// pack-spec
	DropReasonMultiBookPack = "multi_book_pack"
	// every stage
	DropReasonOther = LabelOther
)

// Grab sources, the value of the source label on bindery_grabs_total.
const (
	GrabSourceAuto   = "auto"
	GrabSourceManual = "manual"
)

var (
	dropStageLabels = set(DropStageUsenetJunk, DropStageNonBook, DropStageRelevance, DropStageLanguage, DropStagePackSpec)

	dropReasonLabels = set(
		DropReasonRawPosting, DropReasonChapterFragment, DropReasonAudioPart,
		DropReasonVideoMarkers, DropReasonWebRipTag, DropReasonNonBookCategory,
		DropReasonKeywordsMismatch, DropReasonWordsBetween, DropReasonDifferentAuthor,
		DropReasonSummaryGuide, DropReasonRejectedWord, DropReasonAnotherTitle,
		DropReasonLaterNumber, DropReasonMainTitleOnly, DropReasonRunsOn,
		DropReasonSeriesNameOnly, DropReasonLanguageTag, DropReasonLanguageAttr,
		DropReasonMultiBookPack,
	)

	grabSourceLabels = set(GrabSourceAuto, GrabSourceManual)

	searchReleasesDroppedTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "bindery_search_releases_dropped_total",
		Help: "Releases a search dropped, labelled by filter stage and a fixed reason code. Counts each search run, so the same release dropped by two searches counts twice.",
	}, []string{"stage", "reason"})

	grabsFromFilteredTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "bindery_grabs_from_filtered_total",
		Help: "Manual grabs of a release the search had dropped (taken from the Filtered section), labelled by the stage that dropped it. Counted when the download client accepted it.",
	}, []string{"stage"})
)

func init() {
	Registry.MustRegister(searchReleasesDroppedTotal, grabsFromFilteredTotal)
}

// DropStageLabel bounds a stage to the fixed set, or other.
func DropStageLabel(stage string) string { return bound(stage, dropStageLabels) }

// DropReasonLabel bounds a reason code to the fixed set, or other.
func DropReasonLabel(reason string) string { return bound(reason, dropReasonLabels) }

// GrabSourceLabel bounds a grab source to auto or manual, or other.
func GrabSourceLabel(source string) string { return bound(source, grabSourceLabels) }

// AddSearchDrops records n releases dropped at stage for reason. n of zero or
// less records nothing.
func AddSearchDrops(stage, reason string, n int) {
	if n <= 0 {
		return
	}
	searchReleasesDroppedTotal.WithLabelValues(DropStageLabel(stage), DropReasonLabel(reason)).Add(float64(n))
}

// ObserveGrabFromFiltered records one manual grab of a release the search had
// dropped at stage.
func ObserveGrabFromFiltered(stage string) {
	grabsFromFilteredTotal.WithLabelValues(DropStageLabel(stage)).Inc()
}
