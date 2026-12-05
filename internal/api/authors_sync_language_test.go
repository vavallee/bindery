package api

import (
	"context"
	"errors"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// TestApplyAuthorMajorityLanguageFallback covers the fallback in isolation:
// a strongly-dominant language backfills blank works, a genuinely mixed
// batch is left alone, and too few resolved works to judge from is also
// left alone.
func TestApplyAuthorMajorityLanguageFallback(t *testing.T) {
	t.Run("backfills blank works when one language dominates", func(t *testing.T) {
		books := []models.Book{
			{ForeignID: "1", Language: "eng"},
			{ForeignID: "2", Language: "eng"},
			{ForeignID: "3", Language: "eng"},
			{ForeignID: "4", Language: "eng"},
			{ForeignID: "5", Language: ""}, // unresolved: should be backfilled
			{ForeignID: "6", Language: ""}, // unresolved: should be backfilled
		}
		applyAuthorMajorityLanguageFallback(books, nil)
		for _, b := range books {
			if b.Language != "eng" {
				t.Errorf("book %s: Language = %q, want eng", b.ForeignID, b.Language)
			}
		}
	})

	t.Run("leaves a genuinely mixed-language batch alone", func(t *testing.T) {
		books := []models.Book{
			{ForeignID: "1", Language: "eng"},
			{ForeignID: "2", Language: "eng"},
			{ForeignID: "3", Language: "fre"},
			{ForeignID: "4", Language: "ger"},
			{ForeignID: "5", Language: ""},
		}
		applyAuthorMajorityLanguageFallback(books, nil)
		if books[4].Language != "" {
			t.Errorf("Language = %q, want unchanged (empty) — no language clears the dominance threshold", books[4].Language)
		}
	})

	t.Run("leaves blank works alone when too few works are resolved to judge from", func(t *testing.T) {
		books := []models.Book{
			{ForeignID: "1", Language: "eng"},
			{ForeignID: "2", Language: "eng"},
			{ForeignID: "3", Language: ""},
		}
		applyAuthorMajorityLanguageFallback(books, nil)
		if books[2].Language != "" {
			t.Errorf("Language = %q, want unchanged (empty) — only 2 resolved works is below the minimum sample", books[2].Language)
		}
	})

	t.Run("no-op when nothing is resolved yet", func(t *testing.T) {
		books := []models.Book{
			{ForeignID: "1", Language: ""},
			{ForeignID: "2", Language: ""},
		}
		applyAuthorMajorityLanguageFallback(books, nil)
		for _, b := range books {
			if b.Language != "" {
				t.Errorf("book %s: Language = %q, want unchanged (empty)", b.ForeignID, b.Language)
			}
		}
	})
}

// TestFetchAuthorBooks_MajorityLanguageFallbackRescuesUnresolvedWork covers
// the real-world bug this fallback fixes: a strict "English Only" profile
// (UnknownLanguageBehavior=fail) was rejecting genuinely-English works
// whose language OpenLibrary's edition data simply never resolved, because
// unresolved and confirmed-foreign were indistinguishable to the filter.
// Most of this author's other works resolving to English is now enough to
// rescue the unresolved one instead of dropping it.
func TestFetchAuthorBooks_MajorityLanguageFallbackRescuesUnresolvedWork(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile) failed: %v", err)
	}
	profile.AllowedLanguages = "eng"
	profile.UnknownLanguageBehavior = models.UnknownLanguageFail
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID: "OL990A", Name: "Language Fallback Author", SortName: "Author, Language Fallback",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	works := []models.Book{
		{ForeignID: "OL991W", Title: "Resolved English One", SortTitle: "resolved english one", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
		{ForeignID: "OL992W", Title: "Resolved English Two", SortTitle: "resolved english two", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
		{ForeignID: "OL993W", Title: "Resolved English Three", SortTitle: "resolved english three", Language: "eng",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
		// No sampled edition reported a language for this one (a real,
		// common OpenLibrary data gap), so the majority fallback must rescue it
		// even when the evidence capability also reports it as indeterminate.
		{ForeignID: "OL994W", Title: "Unresolved Language Work", SortTitle: "unresolved language work", Language: "",
			MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "openlibrary"},
	}
	provider := &languageEvidenceMetaProvider{
		stubMetaProvider: stubMetaProvider{name: "openlibrary", works: works},
		evidence: map[string]metadata.AuthorWorkLanguageEvidence{
			"OL994W": {State: metadata.AuthorWorkLanguageIndeterminate},
		},
	}
	agg := metadata.NewAggregator(provider)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	got, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	byTitle := make(map[string]bool, len(got))
	for _, b := range got {
		byTitle[b.Title] = true
	}
	if !byTitle["Unresolved Language Work"] {
		t.Error("work with no resolved language should have been rescued by the majority-language fallback, but was skipped")
	}
	if provider.calls != 1 {
		t.Errorf("language evidence calls = %d, want 1", provider.calls)
	}

	if summary := h.syncSummaries.get(author.ID); summary != nil && summary.SkippedLanguage != 0 {
		t.Errorf("summary.SkippedLanguage = %d, want 0 (the unresolved work should have been rescued, not skipped)", summary.SkippedLanguage)
	}
}

func TestFetchAuthorBooks_EditionSamplingSurvivesIndeterminateEvidence(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ctx := context.Background()
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile): profile=%+v err=%v", profile, err)
	}
	profile.AllowedLanguages = "eng"
	profile.UnknownLanguageBehavior = models.UnknownLanguageFail
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}
	author := &models.Author{
		ForeignID: "hc:sampled-author", Name: "Sampled Author", SortName: "Author, Sampled",
		MetadataProvider: "hardcover", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	provider := &languageEvidenceFillerMetaProvider{
		languageEvidenceMetaProvider: languageEvidenceMetaProvider{
			stubMetaProvider: stubMetaProvider{name: "hardcover", works: []models.Book{{
				ForeignID: "hc:sampled-work", Title: "Sampled Work", SortTitle: "Sampled Work",
				MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "hardcover",
			}}},
			evidence: map[string]metadata.AuthorWorkLanguageEvidence{
				"hc:sampled-work": {State: metadata.AuthorWorkLanguageIndeterminate},
			},
		},
		fillLanguage: "eng",
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(provider), nil, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 || books[0].Language != "eng" {
		t.Fatalf("books = %+v, want the edition-sampled English work", books)
	}
	if provider.calls != 1 || provider.fillCalls != 1 {
		t.Fatalf("evidence calls=%d fill calls=%d, want 1/1", provider.calls, provider.fillCalls)
	}
	if summary := h.syncSummaries.get(author.ID); summary == nil || summary.SkippedLanguage != 0 {
		t.Fatalf("sync summary = %+v, want no language skips", summary)
	}
}

// TestFetchAuthorBooks_HardcoverEditionLanguageEvidence is the regression for
// a translated default edition (for example, a Portuguese default for an
// English work). The default remains useful evidence, but an allowed-language
// edition found by the bounded Hardcover batch query wins for catalogue
// filtering without rewriting the provider's preferred/display language.
// Complete non-allowed evidence and unresolved evidence still honor a strict
// profile.
func TestFetchAuthorBooks_HardcoverEditionLanguageEvidence(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ctx := context.Background()
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile): profile=%+v err=%v", profile, err)
	}
	profile.AllowedLanguages = "eng"
	profile.UnknownLanguageBehavior = models.UnknownLanguageFail
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}
	author := &models.Author{
		ForeignID: "hc:test-author", Name: "Test Author", SortName: "Author, Test",
		MetadataProvider: "hardcover", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	provider := &languageEvidenceMetaProvider{
		stubMetaProvider: stubMetaProvider{name: "hardcover", works: []models.Book{
			{ForeignID: "hc:translated-default", Title: "Translated Default", SortTitle: "Translated Default", Language: "por", MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "hardcover"},
			{ForeignID: "hc:english-default", Title: "English Default", SortTitle: "English Default", Language: "eng", MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "hardcover"},
			{ForeignID: "hc:foreign-only", Title: "Foreign Only", SortTitle: "Foreign Only", Language: "spa", MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "hardcover"},
			{ForeignID: "hc:unresolved", Title: "Unresolved", SortTitle: "Unresolved", Language: "por", MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "hardcover"},
		}},
		evidence: map[string]metadata.AuthorWorkLanguageEvidence{
			"hc:translated-default": {State: metadata.AuthorWorkLanguageAllowed, Language: "eng"},
			"hc:english-default":    {State: metadata.AuthorWorkLanguageAllowed, Language: "eng"},
			"hc:foreign-only":       {State: metadata.AuthorWorkLanguageNotAllowed, Language: "spa"},
			"hc:unresolved":         {State: metadata.AuthorWorkLanguageIndeterminate},
		},
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(provider), nil, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	byTitle := make(map[string]models.Book, len(books))
	for _, book := range books {
		byTitle[book.Title] = book
	}
	wantLanguage := map[string]string{"Translated Default": "por", "English Default": "eng"}
	for title, language := range wantLanguage {
		book, ok := byTitle[title]
		if !ok {
			t.Errorf("%q was rejected by the English-only profile", title)
			continue
		}
		if book.Language != language {
			t.Errorf("%q Language = %q, want preferred/display language %q", title, book.Language, language)
		}
	}
	for _, title := range []string{"Foreign Only", "Unresolved"} {
		if _, ok := byTitle[title]; ok {
			t.Errorf("%q survived a strict English-only profile", title)
		}
	}
	if provider.calls != 1 {
		t.Errorf("language evidence calls = %d, want 1 batched lookup", provider.calls)
	}
	if summary := h.syncSummaries.get(author.ID); summary == nil || summary.SkippedLanguage != 2 {
		t.Fatalf("sync summary = %+v, want two language skips", summary)
	}
}

func TestFetchAuthorBooks_LanguageEvidenceFailureUsesExistingPipeline(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ctx := context.Background()
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	profile, err := profileRepo.GetByID(ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("GetByID(default profile): profile=%+v err=%v", profile, err)
	}
	profile.AllowedLanguages = "eng"
	profile.UnknownLanguageBehavior = models.UnknownLanguageFail
	if err := profileRepo.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}
	author := &models.Author{
		ForeignID: "hc:evidence-error-author", Name: "Evidence Error Author", SortName: "Author, Evidence Error",
		MetadataProvider: "hardcover", Monitored: false,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	works := []models.Book{
		{ForeignID: "hc:english-one", Title: "English One", SortTitle: "English One", Language: "eng", MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "hardcover"},
		{ForeignID: "hc:english-two", Title: "English Two", SortTitle: "English Two", Language: "eng", MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "hardcover"},
		{ForeignID: "hc:english-three", Title: "English Three", SortTitle: "English Three", Language: "eng", MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "hardcover"},
		{ForeignID: "hc:unresolved", Title: "Unresolved", SortTitle: "Unresolved", MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted, MetadataProvider: "hardcover"},
	}
	evidence := make(map[string]metadata.AuthorWorkLanguageEvidence, len(works))
	for _, work := range works {
		evidence[work.ForeignID] = metadata.AuthorWorkLanguageEvidence{State: metadata.AuthorWorkLanguageIndeterminate}
	}
	provider := &languageEvidenceMetaProvider{
		stubMetaProvider: stubMetaProvider{name: "hardcover", works: works},
		evidence:         evidence,
		err:              errors.New("language evidence unavailable"),
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(provider), nil, profileRepo, nil)
	h.FetchAuthorBooks(author, false, models.MediaTypeEbook)

	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != len(works) {
		t.Fatalf("books = %+v, want all %d works retained by scalar/majority fallbacks", books, len(works))
	}
	for _, book := range books {
		if book.Language != "eng" {
			t.Errorf("%q language = %q, want eng", book.Title, book.Language)
		}
	}
	if provider.calls != 1 {
		t.Errorf("language evidence calls = %d, want 1", provider.calls)
	}
	if summary := h.syncSummaries.get(author.ID); summary == nil || summary.SkippedLanguage != 0 || summary.Total != len(works) {
		t.Fatalf("sync summary = %+v, want total=%d and no language skips", summary, len(works))
	}
}

func TestAuthorWorkPassesLanguageFilter_UnrestrictedProfileIgnoresEvidence(t *testing.T) {
	book := models.Book{ForeignID: "hc:work", Language: "por"}
	evidence := map[string]metadata.AuthorWorkLanguageEvidence{
		"hc:work": {State: metadata.AuthorWorkLanguageNotAllowed, Language: "por"},
	}

	allowed, indeterminate := authorWorkPassesLanguageFilter(&book, nil, true, evidence)
	if !allowed || indeterminate {
		t.Fatalf("allowed=%v indeterminate=%v, want true/false for an unrestricted profile", allowed, indeterminate)
	}
	if book.Language != "por" {
		t.Fatalf("language = %q, want original display language preserved", book.Language)
	}
}

func TestAuthorWorkPassesLanguageFilter_EvidenceFallsBackWithoutMutatingDisplayLanguage(t *testing.T) {
	tests := []struct {
		name              string
		scalarLanguage    string
		evidence          metadata.AuthorWorkLanguageEvidence
		unknownFail       bool
		locked            bool
		wantAllowed       bool
		wantIndeterminate bool
	}{
		{
			name: "allowed evidence accepts translated display language", scalarLanguage: "por",
			evidence: metadata.AuthorWorkLanguageEvidence{State: metadata.AuthorWorkLanguageAllowed, Language: "eng"},
			locked:   true, wantAllowed: true,
		},
		{
			name: "definitive non-allowed evidence rejects allowed scalar", scalarLanguage: "eng",
			evidence: metadata.AuthorWorkLanguageEvidence{State: metadata.AuthorWorkLanguageNotAllowed, Language: "spa"},
		},
		{
			name: "indeterminate blank strict", evidence: metadata.AuthorWorkLanguageEvidence{State: metadata.AuthorWorkLanguageIndeterminate},
			unknownFail: true, wantIndeterminate: true,
		},
		{
			name: "indeterminate blank permissive", evidence: metadata.AuthorWorkLanguageEvidence{State: metadata.AuthorWorkLanguageIndeterminate},
			wantAllowed: true, wantIndeterminate: true,
		},
		{
			name: "indeterminate allowed scalar", scalarLanguage: "eng",
			evidence:    metadata.AuthorWorkLanguageEvidence{State: metadata.AuthorWorkLanguageIndeterminate},
			unknownFail: true, wantAllowed: true,
		},
		{
			name: "indeterminate non-allowed scalar", scalarLanguage: "spa",
			evidence:    metadata.AuthorWorkLanguageEvidence{State: metadata.AuthorWorkLanguageIndeterminate},
			unknownFail: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			book := models.Book{ForeignID: "hc:work", Language: tt.scalarLanguage}
			if tt.locked {
				book.LockField(models.BookFieldLanguage)
			}
			evidence := map[string]metadata.AuthorWorkLanguageEvidence{"hc:work": tt.evidence}

			allowed, indeterminate := authorWorkPassesLanguageFilter(&book, []string{"eng"}, tt.unknownFail, evidence)
			if allowed != tt.wantAllowed || indeterminate != tt.wantIndeterminate {
				t.Fatalf("allowed=%v indeterminate=%v, want %v/%v", allowed, indeterminate, tt.wantAllowed, tt.wantIndeterminate)
			}
			if book.Language != tt.scalarLanguage {
				t.Fatalf("language = %q, want display language unchanged at %q", book.Language, tt.scalarLanguage)
			}
			if tt.locked && !book.IsFieldLocked(models.BookFieldLanguage) {
				t.Fatal("language field lock was lost")
			}
		})
	}
}
