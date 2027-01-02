package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/vavallee/bindery/internal/abs"
	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/calibre"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/importer"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/metadata/audnex"
	"github.com/vavallee/bindery/internal/metadata/hardcover"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/pathmap"
)

// SettingDefaultMediaType is the KV key for the global media-type default
// applied to authors created without an explicit mediaType. Value is one of
// models.MediaTypeEbook / MediaTypeAudiobook / MediaTypeBoth; empty or
// unset falls back to ebook for backwards compatibility.
const SettingDefaultMediaType = "default.media_type"

// SettingDefaultMediaTypeStrict is the KV key for the strict media-type policy
// (#1575). "true" narrows/skips catalogue books that don't match
// default.media_type at add/refresh time so single-format users stop
// accumulating un-grabbable rows; any other value (or unset) leaves the
// historical mixed-catalogue behaviour untouched.
//
// It governs catalogue POPULATION only. A book the user adds explicitly is
// created in the format they picked whichever way this is set: AddBook's
// direct insert never consults it, and the single-work catalogue fallback is
// exempt under #1612's rule that an explicit add of one specific work must not
// be vetoed by catalogue-sync heuristics. Silently refusing an explicit user
// action is the worse of the two failures, so the add is honoured and logged
// rather than blocked (#1759).
const SettingDefaultMediaTypeStrict = "default.media_type_strict"

// SettingAuthorDefaultMonitorMode controls which newly discovered books are
// monitored for authors created without an explicit monitorMode.
//
// SettingAuthorDefaultMonitorLatestCount stores the N for monitor_mode=latest
// when authors are created without an explicit monitorLatestCount.
//
// Both are defined in internal/db so the importers can honour them too (#1666);
// re-exported here because the settings surface is this package's.
const (
	SettingAuthorDefaultMonitorMode        = db.SettingAuthorDefaultMonitorMode
	SettingAuthorDefaultMonitorLatestCount = db.SettingAuthorDefaultMonitorLatestCount
	// SettingAuthorDefaultMonitorNewItems is the "Monitor newly discovered
	// books" policy, all or none, for authors created without one (#3958).
	SettingAuthorDefaultMonitorNewItems = db.SettingAuthorDefaultMonitorNewItems
)

// SettingAuthorDefaultQualityProfileID is the quality profile given to authors
// created without one (#3831). Empty means none. Defined in internal/db for
// the same reason as the monitor defaults.
const SettingAuthorDefaultQualityProfileID = db.SettingAuthorDefaultQualityProfileID

// SettingAuthorDefaultMetadataProfileID is the metadata profile given to
// authors created without one, and the fallback for an author whose own
// profile was deleted (#4132). Defined in internal/db.
const SettingAuthorDefaultMetadataProfileID = db.SettingAuthorDefaultMetadataProfileID

// SettingDefaultLibraryRootFolderID is the KV key that stores the ID of the
// root folder used as the fallback library path when an author has no
// per-author RootFolderID. Value is a decimal integer (the root_folder.id);
// empty or unset means fall back to cfg.LibraryDir (the env-var default).
const SettingDefaultLibraryRootFolderID = "library.defaultRootFolderId"

// SettingDefaultAudiobookRootFolderID is the audiobook counterpart of
// SettingDefaultLibraryRootFolderID: the root_folder.id audiobooks land under
// when an author has no per-author AudiobookRootFolderID. Empty or unset means
// fall back to cfg.AudiobookDir (BINDERY_AUDIOBOOK_DIR, itself defaulting to
// the library dir) (#2166).
const SettingDefaultAudiobookRootFolderID = "library.defaultAudiobookRootFolderId"

// SettingMetadataPrimaryProvider is the KV key that selects the primary
// metadata provider used for author/book search and lookup. Valid values are
// "openlibrary" (default), "dnb", "nb", "bnf", "bne", and "hardcover". Empty or unset falls back to
// "openlibrary" for backwards compatibility.
//
// "hardcover" requires a Hardcover API token (SettingHardcoverAPIToken) —
// every Hardcover GraphQL query is authenticated, including search — so the
// setting is rejected while no token is stored, and the boot-time wiring in
// cmd/bindery falls back to OpenLibrary with a warning if the token is later
// removed.
const SettingMetadataPrimaryProvider = "metadata.primary_provider"

// SettingMetadataAuthorWikidata switches on the Wikidata author enricher
// (#3287): an author whose primary provider has no photo or bio gets one from
// Wikimedia Commons and Wikipedia, found by the authority ID Bindery already
// stores. Off by default, so an install that has not chosen it sends
// Wikimedia nothing.
const SettingMetadataAuthorWikidata = "metadata.author_enrichment.wikidata"

// SettingMetadataBookRanobeDB switches on the RanobeDB book enricher (#2012):
// a light novel gets its official English title from RanobeDB, for a match
// with a clear winner, the same volume numbers and a matching author. Off by
// default, so an install that has not chosen it sends RanobeDB nothing.
const SettingMetadataBookRanobeDB = "metadata.book_enrichment.ranobedb"

// SettingMetadataAudnexRegion is the Audible marketplace audnex is asked for
// an ASIN (#3982). Default "us". A German or French ASIN is a 404 in the US
// catalogue and resolves in its own, so an operator whose library is bought
// from another marketplace sets this to match. The values are
// audnex.Regions.
const SettingMetadataAudnexRegion = "metadata.audnex_region"

// SettingMetadataEnrichersDisabled lists the metadata enrichers an operator
// has turned off (#1890): a comma separated list of names from
// MetadataEnrichers, plus the audiobook sources "audible" and "audnex"
// (#2015), which are not enrichers but are switched the same way. Empty, the default, leaves every enricher on. The
// primary provider is never switched off by it: a name that matches the
// current primary is ignored, so changing the primary cannot leave an install
// with no metadata source.
const SettingMetadataEnrichersDisabled = "metadata.enrichers_disabled"

// MetadataEnrichers lists the providers that run as enrichers and so may be
// named in SettingMetadataEnrichersDisabled, in the order the UI presents
// them. Nasjonalbiblioteket, BnF and BNE are not here: they are only ever queried
// as the primary.
var MetadataEnrichers = []string{"openlibrary", "hardcover", "googlebooks", "dnb"}

// ParseMetadataEnrichersDisabled splits a stored
// SettingMetadataEnrichersDisabled value into trimmed, lowercased, deduplicated
// names in the order given. Names are not checked here; see
// IsMetadataSourceToggleName.
func ParseMetadataEnrichersDisabled(value string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(value, ",") {
		name := strings.ToLower(strings.TrimSpace(part))
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// MetadataAudiobookSources lists the two audiobook sources that are not
// enrichers but can be named in SettingMetadataEnrichersDisabled (#2015):
// the Audible catalogue and the audnex lookup.
var MetadataAudiobookSources = []string{"audible", "audnex"}

// MetadataSourceToggles is every name SettingMetadataEnrichersDisabled
// accepts: the enrichers, then the audiobook sources.
func MetadataSourceToggles() []string {
	return append(append([]string(nil), MetadataEnrichers...), MetadataAudiobookSources...)
}

// IsMetadataSourceToggleName reports whether name may appear in
// SettingMetadataEnrichersDisabled.
func IsMetadataSourceToggleName(name string) bool {
	for _, p := range MetadataSourceToggles() {
		if name == p {
			return true
		}
	}
	return false
}

// MetadataPrimaryProviders lists the accepted values of
// SettingMetadataPrimaryProvider, in the order the UI presents them. The first
// entry is the default used when the setting is empty or unset.
var MetadataPrimaryProviders = []string{"openlibrary", "dnb", "nb", "bnf", "bne", "hardcover"}

// IsMetadataPrimaryProviderValid reports whether value names a provider that
// may be promoted to primary. The empty string is valid and means "default".
func IsMetadataPrimaryProviderValid(value string) bool {
	if value == "" {
		return true
	}
	for _, p := range MetadataPrimaryProviders {
		if value == p {
			return true
		}
	}
	return false
}

// Drop-folder handoff settings (#941). When import.mode is "external" and a
// drop folder is configured, bindery renames the finished download into that
// folder (copy/hardlink, never move) instead of leaving it in the download
// dir, then parks the download in StateImportExternal so the library scan
// reconciles the managed copy the external tool (CWA, Calibre, Storyteller…)
// produces. This is the "external tool owns the library" topology, distinct
// from the cwa.ingest_path mirror (where bindery owns the library and copies
// an extra file out). The importer reads these keys as string literals to
// avoid an import cycle; keep the literals in sync with these constants.
const (
	// SettingImportDropFolder is the destination directory for external-mode
	// handoff. Empty/unset disables the feature (external mode behaves as before).
	SettingImportDropFolder = "import.drop_folder"
	// SettingImportDropLayout is "flat" (default — sanely-named file in the
	// folder root, what watch-folder tools expect) or "templated" (recreate the
	// {Author}/{Title (Year)}/… structure inside the drop folder).
	SettingImportDropLayout = "import.drop_layout"
	// SettingImportDropLinkMode is "copy" (default, safest — the external tool
	// typically deletes what it ingests) or "hardlink" (disk-free same-fs). The
	// source is never moved, so the download keeps seeding.
	SettingImportDropLinkMode = "import.drop_link_mode"
	// SettingImportDropPairGating (#942) opts media_type=both books into
	// hold-until-paired handoff on the drop path: "true" holds the first-arriving
	// format (ebook or audiobook) and drops it only once the sibling format is
	// present too, so a paired-reader tool (Storyteller) ingests both together
	// instead of wasting a watch-folder cycle on a half-pair. Unset/"false"
	// (default) keeps the original behaviour — each format drops the moment it
	// completes. Only affects media_type=both books; single-format books are
	// never held. The importer reads this key as a string literal to avoid an
	// import cycle; keep the literal in sync with this constant.
	SettingImportDropPairGating = "import.drop_pair_gating"
	// SettingImportDropPairGatingTimeoutHours (#942) is the escape hatch: it
	// bounds how long a held format waits for its sibling before being dropped
	// alone and finished. Value is a positive integer number of hours; unset,
	// empty, non-numeric, or non-positive falls back to 72h. Without it a
	// never-arriving second format would wedge the first forever. The importer
	// reads this key as a string literal; keep the literal in sync.
	SettingImportDropPairGatingTimeoutHours = "import.drop_pair_gating_timeout_hours"
	// SettingImportWriteOPFSidecar opts imports (and Reorganize moves) into
	// writing a Calibre-style metadata.opf sidecar next to each book, using
	// Bindery's own canonical DB metadata rather than whatever the source
	// file happened to carry. "true" enables it; unset/"false" (default)
	// keeps the prior behaviour — Bindery only ever renames files, it never
	// writes a new one into the library. The importer reads this key as a
	// string literal to avoid an import cycle; keep the literal in sync with
	// this constant.
	SettingImportWriteOPFSidecar = "import.write_opf_sidecar"
	// SettingImportExtractZip lets the importer unpack the .zip a usenet job
	// leaves behind (#4131), inside Bindery's own download folders and under
	// size, count and path guards. Unset or "false" is off (default); "true"
	// turns it on. Off leaves the zip and says the
	// download is waiting for it to be extracted.
	// The importer reads this key as a string literal to avoid an import cycle;
	// keep the literal in sync with this constant.
	SettingImportExtractZip = "import.extract_zip"
)

// SettingLibraryLastScan is the KV key holding the JSON summary of the most
// recent library scan (#965). The blob carries library_dir, audiobook_dir,
// scanned_paths and the absolute path of every unmatched file, so it is one of
// the most path-dense values in the settings table and isAdminOnlySetting
// reserves it. The scanner writes the key as a string literal to avoid an
// import cycle; keep the literal in internal/importer in sync with this
// constant.
const SettingLibraryLastScan = "library.lastScan"

// SettingSearchInterval is the KV key for the wanted-book search cadence.
// Value is a Go duration string (e.g. "12h", "24h"). Empty or unset falls
// back to the scheduler's defaultSearchInterval (12h). Takes effect on restart.
const SettingSearchInterval = "search.interval"

// SettingHardcoverSyncInterval is the KV key for the Hardcover import-list
// sync cadence (#1848). Value is a Go duration string (e.g. "1h", "6h", "24h")
// bounded to [1h, 168h], the same window as SettingSearchInterval. Empty or
// unset falls back to the scheduler's defaultHardcoverSyncInterval (24h, the
// literal the job used before the setting existed). Takes effect on restart.
const SettingHardcoverSyncInterval = "hardcover.sync_interval"

// SettingLibraryScanInterval is the KV key for the library scan cadence (#3692).
// Value is a Go duration string (e.g. "30m", "6h", "24h") bounded to
// [15m, 168h]. Empty or unset falls back to the scheduler's
// defaultLibraryScanInterval (6h, the literal the job used before the setting
// existed). Takes effect on restart.
const SettingLibraryScanInterval = "library.scan_interval"

// SettingAuthorDiscoveryInterval is the KV key for how often each monitored
// author's catalogue is checked for new books by the scheduled discovery job
// (#2236). Value is "off" or a Go duration string bounded to [24h, 720h].
// Empty or unset means off, like the literal "off": discovery creates library
// rows on its own, so it runs only once someone stores an interval. Read on
// every hourly tick, so a change applies without a restart.
const SettingAuthorDiscoveryInterval = "authors.discovery.interval"

// SettingImportAudiobookFlattenMultiDisc (#886) is "true" to flatten multi-disc
// audiobook downloads into a single "Part 001.ext", … sequence on import, or
// unset/"false" (default) to preserve the download's disc-folder layout.
// Flattening only ever runs in copy/hardlink import mode — the backend enforces
// that restriction at import time regardless of this flag, because flattening
// renames files and must never touch a still-seeding source in move mode. The
// importer reads this key as a string literal to avoid an import cycle; keep
// the literal in sync with this constant.
const SettingImportAudiobookFlattenMultiDisc = "import.audiobook.flatten_multi_disc"

// SettingNamingAudiobookFileTemplate is the per-file audiobook naming template
// (#1126). Empty (the default) preserves the download's internal layout; a
// non-empty value flattens every audiobook folder and renames each track from
// the template, whose {Part} token carries the playback order. The importer
// reads this key as a string literal to avoid an import cycle; keep the literal
// in sync with this constant.
const SettingNamingAudiobookFileTemplate = "naming.audiobook_file_template"

// SettingImportMode is the placement mode for completed downloads. Recognised
// values are "auto" (empty/unset behaves identically — hardlink when the source
// and destination share a filesystem, else copy; preserves seeding), "move"
// (relocate the source, breaking seeding), "copy", "hardlink", and "external"
// (hand off to a sibling tool). The importer reads this key as a string literal
// (configuredImportMode) to avoid an import cycle; keep the literal in sync.
const SettingImportMode = "import.mode"

// Per format import routing (#1632). A Calibre-Web-Automated + Audiobookshelf
// library needs ebooks handed to CWA's ingest folder (external) while
// audiobooks land in the audiobook root where ABS scans them, and one global
// import.mode cannot say that. The importer reads both keys as string
// literals (configuredImportModeFor, dropFolderFor) to avoid an import cycle;
// keep the literals in sync.
const (
	// SettingImportAudiobookMode overrides SettingImportMode for audiobooks.
	// Empty/unset (the default) means "same as import.mode", so an install
	// that never sets it behaves exactly as before. Otherwise it takes the
	// same values as import.mode; an explicit "auto" means auto for
	// audiobooks even when import.mode names a mode.
	SettingImportAudiobookMode = "import.audiobook.mode"
	// SettingImportAudiobookDropFolder is the drop folder audiobooks are
	// handed off into when their effective mode is external. Empty/unset
	// falls back to SettingImportDropFolder, which keeps one shared folder
	// (what Storyteller pair gating, #942, wants).
	SettingImportAudiobookDropFolder = "import.audiobook.drop_folder"
)

// Post-download content checks (#3015, #3246). After a download is tied to a
// wanted book, the importer compares what the files say about themselves (an
// EPUB's title and author, an audiobook's album and track tags) with that book.
// Each media type has its own setting: "off" skips the check, "warn" (the
// default, and what an unset or unrecognised value reads as) imports and records
// what was found on the bookImported event and webhook as contentCheck, and
// "block" refuses the download like the language and format checks do. The
// importer reads both keys as string literals to avoid an import cycle; keep the
// literals in sync.
const (
	SettingImportEbookContentCheck     = "import.ebook.content_check"
	SettingImportAudiobookContentCheck = "import.audiobook.content_check"
)

// contentCheckValues are the values the content check settings accept, in the
// order the UI offers them.
var contentCheckValues = []string{"off", "warn", "block"}

// validateContentCheckValue checks one content check mode. Empty is accepted and
// reads as the default, warn.
func validateContentCheckValue(key, value string) error {
	if value == "" {
		return nil
	}
	for _, v := range contentCheckValues {
		if value == v {
			return nil
		}
	}
	return fmt.Errorf("%s %q is not one of: %s", key, value, strings.Join(contentCheckValues, ", "))
}

// importModeValues are the values import.mode and import.audiobook.mode both
// accept, in the order the UI offers them.
var importModeValues = []string{"auto", "move", "copy", "hardlink", "external"}

// validateImportModeValue checks one import mode value for key. Empty is
// accepted: for import.mode it means auto, for import.audiobook.mode it means
// "same as import.mode". A typo must fail loudly here rather than silently
// fall through at import time, where the operator would think Move or
// External was in effect.
func validateImportModeValue(key, value string) error {
	if value == "" {
		return nil
	}
	for _, v := range importModeValues {
		if value == v {
			return nil
		}
	}
	return fmt.Errorf("%s %q is not one of: %s", key, value, strings.Join(importModeValues, ", "))
}

// SettingImportSourceFolders is the admin configured list of extra folders the
// manual import may browse and read from (#2168), one absolute path per line.
// Unlike root folders these are never a destination: no author is filed there
// and no library scan walks them.
const SettingImportSourceFolders = "import.source_folders"

// ParseImportSourceFolders splits the stored value into trimmed, non empty,
// cleaned absolute paths. Relative entries are dropped, so a hand edited row
// can never widen containment to a path anchored on the working directory.
func ParseImportSourceFolders(value string) []string {
	var out []string
	for _, line := range strings.Split(value, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !filepath.IsAbs(line) {
			continue
		}
		out = append(out, filepath.Clean(line))
	}
	return out
}

// validateImportSourceFolders requires every line to be an absolute path to an
// existing directory, and refuses the filesystem root, which would make the
// whole container readable by manual import.
func validateImportSourceFolders(value string) error {
	if n := len(ParseImportSourceFolders(value)); n > maxImportSourceFolders {
		return fmt.Errorf("%s lists %d folders; the limit is %d", SettingImportSourceFolders, n, maxImportSourceFolders)
	}
	for _, line := range strings.Split(value, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if err := requireAbsolutePath(SettingImportSourceFolders, line); err != nil {
			return err
		}
		if filepath.Clean(line) == string(filepath.Separator) {
			return fmt.Errorf("%s must not be the filesystem root", SettingImportSourceFolders)
		}
		if err := validateDropFolderValue(SettingImportSourceFolders, line); err != nil {
			return err
		}
	}
	return nil
}

// requireAbsolutePath refuses a path anchored on the working directory, which
// means nothing to the person typing it. It is the platform's own rule, so a
// drive letter or UNC path passes on Windows. Only writes are checked: a
// relative value already stored keeps being read.
func requireAbsolutePath(key, value string) error {
	if !filepath.IsAbs(value) {
		return fmt.Errorf("%s %q must be %s", key, value, absolutePathWanted(runtime.GOOS))
	}
	return nil
}

// absolutePathWanted words the refusal. On Windows a rooted path such as /books
// is not absolute, so saying "absolute" alone would not tell them what to add.
func absolutePathWanted(goos string) string {
	if goos == "windows" {
		return `an absolute path with a drive letter or UNC share, such as C:\books or \\server\books`
	}
	return "an absolute path"
}

// validateIntSetting checks one int key against its descriptor. Empty is
// accepted and reads as the default.
func validateIntSetting(d SettingDescriptor, value string) error {
	if value == "" {
		return nil
	}
	n, err := strconv.ParseInt(value, 10, 64)
	low, lowErr := strconv.ParseInt(d.Min, 10, 64)
	high, highErr := strconv.ParseInt(d.Max, 10, 64)
	if err == nil && (lowErr != nil || n >= low) && (highErr != nil || n <= high) {
		return nil
	}
	switch {
	case lowErr == nil && highErr == nil:
		return fmt.Errorf("%s %q must be a whole number from %s to %s", d.Key, value, d.Min, d.Max)
	case lowErr == nil:
		return fmt.Errorf("%s %q must be a whole number of %s or more", d.Key, value, d.Min)
	default:
		return fmt.Errorf("%s %q must be a whole number", d.Key, value)
	}
}

// validateDropFolderValue checks one drop folder path for key. Empty is
// accepted (feature off, or for the audiobook folder, use import.drop_folder);
// a non-empty value must be an absolute path to an existing directory so a typo
// fails loudly here, not silently at import time.
func validateDropFolderValue(key, value string) error {
	if value == "" {
		return nil
	}
	if err := requireAbsolutePath(key, value); err != nil {
		return err
	}
	info, err := os.Stat(value)
	if err != nil {
		return fmt.Errorf("%s %q: %w (ensure the path is accessible inside the bindery container, check volume mounts)", key, value, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s %q is not a directory", key, value)
	}
	return nil
}

// SettingGoogleBooksAPIKey and LegacySettingGoogleBooksAPIKey are the two keys
// the Google Books API key has been stored under. Neither matches the naming
// convention isSecretSetting's patterns expect (camelCase in one, no dot
// before api_key in the other), so both are enumerated explicitly. cmd/bindery
// reads the key at startup through these constants so the two spellings cannot
// drift apart from the filter again (#2351).
const (
	SettingGoogleBooksAPIKey       = "googlebooks.apiKey"   //nolint:gosec // settings key name, not a credential value
	LegacySettingGoogleBooksAPIKey = "google_books_api_key" //nolint:gosec // settings key name, not a credential value
)

type SettingsHandler struct {
	settings   *db.SettingsRepo
	dailyQuota *hardcover.DailyQuota
	onChange   SettingsChangeHook
	// protectedDirs are Bindery's own data and database folders; an import
	// source folder may not be, contain or resolve into one (#2168).
	protectedDirs []string
	// hardcoverTransport replaces the Hardcover test client's transport in
	// tests; nil in the running server.
	hardcoverTransport http.RoundTripper
}

// WithProtectedDirs names the folders an import source folder must not cover.
func (h *SettingsHandler) WithProtectedDirs(dirs ...string) *SettingsHandler {
	for _, d := range dirs {
		if strings.TrimSpace(d) != "" {
			h.protectedDirs = append(h.protectedDirs, d)
		}
	}
	return h
}

// maxImportSourceFolders caps the import.source_folders list.
const maxImportSourceFolders = 32

// pathWithin reports whether child is parent or lies beneath it.
func pathWithin(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// validateImportSourceTargets resolves each configured path through symlinks
// and refuses one that lands on the filesystem root, on a protected folder, or
// above one. The lexical check in validateImportSourceFolders cannot see a
// link such as /imports/all pointing at /.
func (h *SettingsHandler) validateImportSourceTargets(value string) error {
	var protected []string
	for _, d := range h.protectedDirs {
		if real, err := filepath.EvalSymlinks(d); err == nil {
			protected = append(protected, real)
		}
		protected = append(protected, filepath.Clean(d))
	}
	for _, line := range ParseImportSourceFolders(value) {
		real, err := filepath.EvalSymlinks(line)
		if err != nil {
			return fmt.Errorf("%s %q: %w", SettingImportSourceFolders, line, err)
		}
		if real == string(filepath.Separator) {
			return fmt.Errorf("%s %q resolves to the filesystem root", SettingImportSourceFolders, line)
		}
		for _, p := range protected {
			if pathWithin(real, p) || pathWithin(p, real) {
				return fmt.Errorf("%s %q is, contains or is inside Bindery's own data folder", SettingImportSourceFolders, line)
			}
		}
	}
	return nil
}

// SettingsChangeHook runs after a setting has been stored (PUT) or removed
// (DELETE), so a component that read the setting at boot can pick the new
// value up without a restart. handled reports whether the hook acts on key at
// all; err reports that it does but could not apply the change. The write has
// already succeeded either way and is never rolled back: the hook's error
// only reaches the log and the response's appliedLive flag.
type SettingsChangeHook func(ctx context.Context, key string) (handled bool, err error)

// WithDailyQuota shares the same pause with the API test button.
func (h *SettingsHandler) WithDailyQuota(q *hardcover.DailyQuota) *SettingsHandler {
	h.dailyQuota = q
	return h
}

// WithChangeHook installs the hook every successful write runs. cmd/bindery
// uses it to rebuild the metadata providers when the primary provider, the
// Google Books key or the Hardcover token changes (#1771). Without one,
// writes behave as before and the response carries no appliedLive flag.
func (h *SettingsHandler) WithChangeHook(hook SettingsChangeHook) *SettingsHandler {
	h.onChange = hook
	return h
}

// runChangeHook runs the hook for key and returns the appliedLive value for
// the response: nil when nothing acts on key, otherwise whether the change
// took effect immediately.
func (h *SettingsHandler) runChangeHook(ctx context.Context, key string) *bool {
	if h.onChange == nil {
		return nil
	}
	handled, err := h.onChange(ctx, key)
	if !handled {
		return nil
	}
	applied := err == nil
	return &applied
}

func NewSettingsHandler(settings *db.SettingsRepo) *SettingsHandler {
	return &SettingsHandler{settings: settings}
}

// isSecretSetting reports whether a settings key holds sensitive material
// that must not leak through the generic settings endpoints. Reads on
// /api/v1/setting and /api/v1/setting/{key} are available to every
// authenticated user for keys that isAdminOnlySetting does not reserve (the
// dedicated /auth/* endpoints handle admin-only secret config), so any new
// sensitive key must either be added to the explicit list below or match one
// of the suffix/prefix patterns.
//
// This is the stricter of the two classifiers: a secret is withheld from
// admins too. isAdminOnlySetting treats every secret as admin only, so adding
// a key here also removes it from a non-admin's reach without a second edit.
//
// Design choice: hybrid allowlist-by-pattern + explicit denylist for one-offs.
// A pure enumerated denylist drifts — every new `*.api_key`, `*.api_token`,
// `auth.session_secret_previous`, `auth.oidc.*` added in a future release
// would have to remember to update this function or it leaks silently. The
// pattern check fails closed for the common cases; the explicit list catches
// the misnamed ones (auth.oidc.providers in particular: the JSON blob
// embeds client_secret values per provider but the key itself doesn't
// match a `*_secret` suffix).
func isSecretSetting(key string) bool {
	// 1. Explicit one-offs that don't match the patterns below.
	switch key {
	case "auth.hardcover_daily_holds",
		"auth.hardcover_rejected_holds",
		SettingAuthAPIKey,
		SettingAuthSessionSecret,
		SettingAuthSessionSecretPrevious,
		SettingAuthMode,
		SettingOIDCProviders,
		SettingABSAPIKey,
		SettingHardcoverAPIToken,
		SettingCalibrePluginAPIKey,
		SettingGrimmoryAPIKey, SettingMediaServers,
		SettingGoogleBooksAPIKey,
		LegacySettingGoogleBooksAPIKey:
		return true
	}
	// 2. Defensive suffix/prefix patterns for keys that follow the bindery
	//    convention. Anything new that follows the convention is denied by
	//    default; anything that doesn't has to be added to the explicit list.
	if strings.HasSuffix(key, ".api_key") ||
		strings.HasSuffix(key, ".api_token") ||
		strings.HasSuffix(key, "_secret") ||
		strings.Contains(key, "_secret_") || // covers session_secret_previous-style variants
		strings.HasSuffix(key, ".password") ||
		strings.HasSuffix(key, "_password") ||
		strings.HasSuffix(key, ".client_secret") ||
		strings.HasPrefix(key, "auth.oidc.") {
		return true
	}
	// 3. Case-insensitive catch-all for the same idea. The patterns above are
	//    anchored on the snake_case-with-a-dot convention, which is why
	//    `googlebooks.apiKey` and `google_books_api_key` both slipped through
	//    and shipped the Google Books key to every authenticated caller
	//    (#2351). Folding the case and dropping the separator requirement
	//    means the next key someone names apiKey / apitoken is denied by
	//    default instead of leaking until an audit finds it.
	lower := strings.ToLower(key)
	if strings.HasSuffix(lower, "apikey") ||
		strings.HasSuffix(lower, "api_key") ||
		strings.HasSuffix(lower, "apitoken") ||
		strings.HasSuffix(lower, "api_token") {
		return true
	}
	return false
}

// isWritableSecretSetting reports whether a secret key may still be written
// through the generic settings endpoint (it stays hidden from reads/list — it's
// write-only, not exposed). These are integration credentials the user sets in
// the settings UI and that have no dedicated handler of their own. The ABS and
// Grimmory keys are absent here on purpose: they're persisted by their own
// connection-test handlers, not the generic PUT.
//
// The Google Books key is here for the same reason as the Hardcover token: the
// API Keys tab writes it through the generic PUT, so classifying it as a
// secret (#2351) has to leave the write path open or the field stops saving.
// The read side is now hidden, so the input renders blank and a save rotates
// the stored key, matching the Hardcover token's behaviour.
func isWritableSecretSetting(key string) bool {
	return key == SettingHardcoverAPIToken ||
		key == SettingCalibrePluginAPIKey ||
		key == SettingGoogleBooksAPIKey ||
		key == LegacySettingGoogleBooksAPIKey
}

// SettingRecommendationsEnabled is "true" to run the recommendation engine and
// show the Discover page's suggestions; anything else (or unset) turns both
// off. The recommender and scheduler read it as a string literal; keep those in
// sync with this constant.
const SettingRecommendationsEnabled = "recommendations.enabled"

// nonAdminReadableSettings is the complete list of settings a non admin may
// read through GET /api/v1/setting and GET /api/v1/setting/{key} (#2361).
// Every other key is admin only. It is an allowlist on purpose: the denylist
// it replaces only covered what somebody had thought to list, and a scan of
// v1.40.0 found integration base URLs, the Grimmory username and the telemetry
// install id still readable by any account.
//
// Each entry is here because a screen a non admin can open reads it, and the
// screen copes with the key being absent (it falls back to a default), so a
// key can be dropped from this list without breaking a page:
//
//   - recommendations.enabled: DiscoverPage, to decide whether to show
//     suggestions.
//   - metadata.primary_provider: AddToLibraryModal, for the provider notice.
//   - library.defaultRootFolderId, library.defaultAudiobookRootFolderId,
//     default.media_type, author.default_monitor_mode and
//     author.default_monitor_latest_count and author.default_monitor_new_items:
//     authorAddDefaults, which preselects
//     the add author dialog. Root folder ids are numbers, not paths; the paths
//     themselves live behind GET /rootfolder.
//   - author.default_quality_profile_id: authorAddDefaults again, for the
//     quality profile picker (#3831). A quality profile id, and the profiles
//     themselves are already listable by every non requester account through
//     GET /qualityprofile.
//   - author.default_metadata_profile_id: authorAddDefaults too, for the
//     metadata profile picker (#4132). A metadata profile id, and those
//     profiles are listable by every account through GET /metadataprofile.
//
// Adding a key here hands its value to every authenticated account, so a new
// entry needs a non admin screen that reads it and a value that says nothing
// about the server: no path, URL, hostname, username, id or credential.
var nonAdminReadableSettings = map[string]bool{
	SettingRecommendationsEnabled:          true,
	SettingMetadataPrimaryProvider:         true,
	SettingDefaultLibraryRootFolderID:      true,
	SettingDefaultAudiobookRootFolderID:    true,
	SettingDefaultMediaType:                true,
	SettingAuthorDefaultMonitorMode:        true,
	SettingAuthorDefaultMonitorLatestCount: true,
	SettingAuthorDefaultMonitorNewItems:    true,
	SettingAuthorDefaultQualityProfileID:   true,
	SettingAuthorDefaultMetadataProfileID:  true,
}

// isAdminOnlySetting reports whether a settings key may only be read by an
// admin. It is the read side counterpart of the auth.RequireAdmin gate that
// already guards PUT and DELETE on /api/v1/setting/{key}.
//
// Since #2361 the default is admin only: a key is readable by a non admin only
// when it is on nonAdminReadableSettings and is not a secret. That covers the
// filesystem paths the first #2361 pass reserved by name (calibre and drop
// folder paths, the two path remaps, the library.lastScan blob) and also
// everything nobody had listed, such as integration base URLs and usernames,
// indexer and provider settings, and telemetry.install_id.
//
// Relationship to isSecretSetting, which #2361 warns must not drift out of
// agreement with this function: every secret is admin only by construction,
// because the first thing here is a delegation to isSecretSetting, so a
// secret stays hidden even if somebody adds it to the allowlist by mistake.
//
//   - A secret is hidden from everybody, admins included. Its value has no
//     reason to travel back to a browser at all, so List omits it and Get 404s.
//   - An admin only key is hidden from non admins by the same two shapes and
//     returned intact to an admin, because the Settings screens that own these
//     keys have to render the stored value for the operator to edit it.
//
// API key requests are stamped admin by auth.Middleware, so a script or third
// party client using the API key still reads every non secret key.
//
// SettingLibraryLastScan has a second door: GET /api/v1/library/scan/status
// serves the same blob verbatim. That route is mounted behind
// auth.RequireAdmin by registerLibraryScanStatusRoute in cmd/bindery (#2361),
// so both ways to the value are admin only.
func isAdminOnlySetting(key string) bool {
	// Every secret is admin only. Stated as a delegation rather than by
	// re-listing the keys so the two classifiers cannot drift apart: a key
	// added to isSecretSetting is admin only the same day.
	if isSecretSetting(key) {
		return true
	}
	return !nonAdminReadableSettings[key]
}

// callerIsAdmin reports whether the request carries the admin role, read from
// the same context value auth.RequireAdmin consults so the read gate and the
// write gate can never diverge. API key and trusted local requests are stamped
// admin by auth.Middleware, so machine to machine integrations keep seeing the
// full settings list.
func callerIsAdmin(r *http.Request) bool {
	return auth.UserRoleFromContext(r.Context()) == "admin"
}

func (h *SettingsHandler) List(w http.ResponseWriter, r *http.Request) {
	settings, err := h.settings.List(r.Context())
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	admin := callerIsAdmin(r)
	filtered := make([]models.Setting, 0, len(settings))
	for _, s := range settings {
		// Secrets are dropped for everyone; admin only keys are dropped for
		// non admins. Same omit-the-entry shape in both cases, so a caller
		// cannot tell "hidden from you" from "never set" and no third
		// response shape enters the API.
		if isSecretSetting(s.Key) {
			continue
		}
		if !admin && isAdminOnlySetting(s.Key) {
			continue
		}
		filtered = append(filtered, s)
	}
	writeJSON(w, http.StatusOK, filtered)
}

// Descriptors serves the settings registry: one entry per key Bindery knows
// about, with its type, default, accepted values, a one line description,
// whether a change needs a restart, and whether anything reads it at all. It
// carries no stored values, only the shape of each key.
//
// Admin only, and mounted under the same auth.RequireAdmin group as PUT and
// DELETE. Writing a setting is already admin only, so the registry is of no use
// to an account that cannot act on it, and #2361 moved this surface towards
// closing rather than opening. Widening it later is a one line change; narrowing
// it after a release would break whoever started depending on it.
//
// The route is /settings/descriptors rather than /setting/descriptors so it
// cannot shadow a key: a static segment under /setting/{key} would silently
// make a key of that name unreadable, which is the same class of quiet failure
// this registry exists to remove.
func (h *SettingsHandler) Descriptors(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, SettingDescriptors())
}

func (h *SettingsHandler) Get(w http.ResponseWriter, r *http.Request) {
	key := chi.URLParam(r, "key")
	// Mirrors List: a secret 404s for everyone, an admin only key 404s for a
	// non admin. Matching the existing secret response rather than inventing
	// an empty-value variant keeps the endpoint down to two outcomes.
	if isSecretSetting(key) || (!callerIsAdmin(r) && isAdminOnlySetting(key)) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "setting not found"})
		return
	}
	s, err := h.settings.Get(r.Context(), key)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if s == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "setting not found"})
		return
	}
	writeJSON(w, http.StatusOK, s)
}

func (h *SettingsHandler) Set(w http.ResponseWriter, r *http.Request) {
	key := chi.URLParam(r, "key")
	if isSecretSetting(key) && !isWritableSecretSetting(key) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "this secret setting cannot be set through the generic settings API; use its dedicated settings screen"})
		return
	}
	var req struct {
		Value string `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	value := normalizeSettingValue(key, req.Value)
	// "Bearer" or a pair of quotes normalises to nothing. Storing that would
	// wipe the saved token; only an empty value clears it.
	if key == SettingHardcoverAPIToken && value == "" && strings.TrimSpace(req.Value) != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": errNoTokenInValue})
		return
	}
	if err := validateSettingValue(key, value); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := h.validateSettingDependencies(r.Context(), key, value); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	// A credential belongs to the server it was issued for: moving the URL
	// through this route clears it instead of sending it to the new address.
	cleared, err := clearCredentialsOnURLChange(r.Context(), h.settings, key, value)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if err := h.settings.Set(r.Context(), key, value); err != nil {
		writeServerError(w, r, err)
		return
	}
	// Clearing the Google Books key removes the old spelling too, or the
	// credential the user removed would stay in the database.
	if key == SettingGoogleBooksAPIKey && value == "" {
		if err := h.settings.Delete(r.Context(), LegacySettingGoogleBooksAPIKey); err != nil {
			writeServerError(w, r, err)
			return
		}
	}
	appliedLive := h.runChangeHook(r.Context(), key)
	if isSecretSetting(key) {
		resp := map[string]any{"key": key, "value": ""}
		if appliedLive != nil {
			resp["appliedLive"] = *appliedLive
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}
	resp := settingSetResponse{Setting: &models.Setting{Key: key, Value: value}, AppliedLive: appliedLive, CredentialsCleared: cleared}
	if s, err := h.settings.Get(r.Context(), key); err == nil && s != nil {
		resp.Setting = s
	}
	resp.Warning, resp.WarningCode = h.settingSaveWarning(r.Context(), key)
	writeJSON(w, http.StatusOK, resp)
}

// settingSetResponse is what a setting write answers: the stored setting,
// and a warning when the value saved but cannot work as configured.
type settingSetResponse struct {
	*models.Setting
	Warning     string `json:"warning,omitempty"`
	WarningCode string `json:"warningCode,omitempty"`
	// CredentialsCleared names the settings keys whose saved credential was
	// dropped because this write moved a service URL. Never their values.
	CredentialsCleared []string `json:"credentialsCleared,omitempty"`
	// AppliedLive is present only for a setting something applies at
	// runtime (today the metadata provider settings, #1771): true when the
	// change is already in effect, false when it saved but takes effect at
	// the next restart.
	AppliedLive *bool `json:"appliedLive,omitempty"`
}

// warningCalibredbMissing is the warning code for a calibredb write mode
// with no calibredb where Bindery runs (#1940).
const warningCalibredbMissing = "calibredb_missing"

// settingSaveWarning checks a just saved setting against the environment.
//
// A calibredb write mode is saved even when there is no calibredb to run
// (#1940), because refusing would leave the user unable to save the mode
// they will make work by installing Calibre, but saying nothing is how the
// official image, which has no Calibre at all, came to drop every import on
// the floor with a successful looking import and a single WARN line. So the
// save answers with the reason, and the Calibre settings tab shows it.
func (h *SettingsHandler) settingSaveWarning(ctx context.Context, key string) (string, string) {
	if key != SettingCalibreMode && key != SettingCalibreBinaryPath {
		return "", ""
	}
	if LoadCalibreMode(ctx, h.settings) != calibre.ModeCalibredb {
		return "", ""
	}
	cfg := LoadCalibreConfig(ctx, h.settings)
	cfg.Enabled = true
	client := calibre.New(cfg)
	if _, err := client.Locate(); err != nil {
		code := ""
		if calibre.IsCalibredbUnusable(err) {
			code = warningCalibredbMissing
		}
		return err.Error(), code
	}
	// The file is there; whether it starts is another matter on the official
	// image, where a mounted Calibre install has no libraries to load. Ask it
	// for its version, briefly, and warn only when it cannot run at all. Any
	// other trouble, such as the library path, is Test connection's to report.
	tctx, cancel := context.WithTimeout(ctx, calibredbSaveProbeTimeout)
	defer cancel()
	if _, err := client.Test(tctx); calibre.IsCalibredbUnusable(err) {
		return err.Error(), warningCalibredbMissing
	}
	return "", ""
}

// calibredbSaveProbeTimeout bounds the version check a calibredb save runs.
const calibredbSaveProbeTimeout = 10 * time.Second

// validateSettingDependencies rejects values that are well-formed on their own
// but invalid given the rest of the stored configuration. validateSettingValue
// is deliberately pure (it is reused by tests and by callers without a repo),
// so cross-setting rules live here where the settings repo is in hand.
func (h *SettingsHandler) validateSettingDependencies(ctx context.Context, key, value string) error {
	switch key {
	case SettingImportSourceFolders:
		return h.validateImportSourceTargets(value)
	case SettingAuthorDefaultQualityProfileID:
		// A typo'd id would otherwise save and quietly do nothing, since the
		// read side treats a missing profile as no default.
		return db.ValidateDefaultAuthorQualityProfileID(ctx, h.settings, value)
	case SettingAuthorDefaultMetadataProfileID:
		return db.ValidateDefaultAuthorMetadataProfileID(ctx, h.settings, value)
	case SettingMetadataPrimaryProvider:
		if value != "hardcover" {
			return nil
		}
		// Hardcover authenticates every GraphQL query, search included: an
		// unauthenticated request returns "Unable to verify token". Promoting
		// it to primary without a token would make every author/book lookup
		// fail, so refuse the setting instead of storing a config that cannot
		// work.
		if GetHardcoverAPIToken(ctx, h.settings) == "" {
			return fmt.Errorf("metadata.primary_provider %q requires a Hardcover API token — add one under Settings → API Keys first", value)
		}
	case SettingHardcoverAPIToken:
		// Same rule from the other side: clearing the token while Hardcover is
		// the primary provider would leave the instance with a provider that
		// errors on every lookup.
		if value != "" {
			return nil
		}
		if s, _ := h.settings.Get(ctx, SettingMetadataPrimaryProvider); s != nil && s.Value == "hardcover" {
			return fmt.Errorf("hardcover.api_token cannot be cleared while metadata.primary_provider is %q — switch the primary provider first", s.Value)
		}
	}
	return nil
}

func normalizeSettingValue(key, value string) string {
	if key == SettingHardcoverAPIToken {
		return hardcover.NormalizeAPIToken(value)
	}
	if key == SettingMetadataEnrichersDisabled {
		return strings.Join(ParseMetadataEnrichersDisabled(value), ",")
	}
	return value
}

type HardcoverTestResponse struct {
	OK               bool   `json:"ok"`
	TokenConfigured  bool   `json:"tokenConfigured"`
	SearchResults    int    `json:"searchResults"`
	SampleSeriesID   string `json:"sampleSeriesId,omitempty"`
	SampleTitle      string `json:"sampleTitle,omitempty"`
	CatalogOK        bool   `json:"catalogOk"`
	CatalogBookCount int    `json:"catalogBookCount,omitempty"`
	Message          string `json:"message,omitempty"`
	Error            string `json:"error,omitempty"`
}

// errNoTokenInValue refuses a non blank value with no token left in it.
const errNoTokenInValue = "that text holds no Hardcover token"

// maxTestCredentialBody bounds the optional candidate credential a test
// request may carry.
const maxTestCredentialBody = 8 << 10

// decodeTestBody reads the optional JSON body of a connection test. No body at
// all is the plain "test what is saved" request.
func decodeTestBody(w http.ResponseWriter, r *http.Request, into any) bool {
	if r.Body == nil {
		return true
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxTestCredentialBody)).Decode(into)
	if err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return false
	}
	return true
}

// TestHardcover probes Hardcover with the saved token, or with the token in the
// optional body ({"token": "..."}). A candidate token is tried without being
// stored, logged or echoed, and without the shared hold store, so a bad one
// records no pause and the saved token keeps working.
func (h *SettingsHandler) TestHardcover(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if !decodeTestBody(w, r, &req) {
		return
	}
	token := GetHardcoverAPIToken(r.Context(), h.settings)
	result := HardcoverTestResponse{TokenConfigured: token != ""}
	candidate := hardcover.NormalizeAPIToken(req.Token)
	// Falling back to the saved token here would report the typed text as
	// working.
	if candidate == "" && strings.TrimSpace(req.Token) != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": errNoTokenInValue})
		return
	}
	if candidate == hardcover.NormalizeAPIToken(token) {
		candidate = ""
	}
	if candidate != "" {
		if err := validateSettingValue(SettingHardcoverAPIToken, candidate); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		token = candidate
	}
	if token == "" {
		result.Error = "Hardcover API token is not configured"
		writeJSON(w, http.StatusOK, result)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	// A user retesting after fixing the token on Hardcover's side must reach
	// Hardcover even while a rejected token hold is live (#3101). A daily quota
	// hold still answers without a request.
	ctx = hardcover.WithRejectedTokenProbe(ctx)

	client := hardcover.New().WithToken(token)
	if h.hardcoverTransport != nil {
		client = client.WithTransport(h.hardcoverTransport)
	}
	if candidate == "" {
		client = client.WithDailyQuota(h.dailyQuota)
	}
	// An upstream error body must not hand a candidate token back.
	// A refused candidate also pauses nothing, so it gets Hardcover's answer
	// without the "requests are paused" sentence a refused saved token carries.
	redact := func(err error) string {
		if candidate == "" {
			return err.Error()
		}
		msg := err.Error()
		var rejected *metadata.TokenRejectedError
		if candidate != GetHardcoverAPIToken(r.Context(), h.settings) && errors.As(err, &rejected) {
			if rejected.Cause != nil {
				msg = rejected.Cause.Error()
			} else {
				msg = "Hardcover rejected the API token"
			}
		}
		return strings.ReplaceAll(msg, candidate, "[redacted]")
	}
	series, err := client.SearchSeries(ctx, "Dune", 3)
	if err != nil {
		result.Error = redact(err)
		writeJSON(w, http.StatusOK, result)
		return
	}
	result.SearchResults = len(series)
	if len(series) == 0 {
		result.Error = "Hardcover search returned no series for Dune"
		writeJSON(w, http.StatusOK, result)
		return
	}

	result.SampleSeriesID = series[0].ForeignID
	result.SampleTitle = series[0].Title
	catalog, err := client.GetSeriesCatalog(ctx, series[0].ForeignID)
	if err != nil {
		result.Error = redact(err)
		writeJSON(w, http.StatusOK, result)
		return
	}
	if catalog == nil {
		result.Error = "Hardcover catalog lookup returned no series"
		writeJSON(w, http.StatusOK, result)
		return
	}

	if candidate != "" {
		// Hardcover accepted it, so a pause left from an earlier rejection of
		// this same token is stale; saving it must not start out paused.
		if err := h.dailyQuota.ForgetRejection(r.Context(), candidate); err != nil {
			slog.Warn("clear Hardcover rejected token hold", "error", err)
		}
	}
	result.CatalogOK = true
	result.CatalogBookCount = len(catalog.Books)
	result.OK = true
	result.Message = fmt.Sprintf("Found %d series; catalog %q has %d books", result.SearchResults, catalog.Title, len(catalog.Books))
	writeJSON(w, http.StatusOK, result)
}

// validateCalibrePluginURL is the rule for a plugin URL, whether it is being
// saved or only tried by Test connection. Empty is valid: it clears the setting.
func validateCalibrePluginURL(value string) error {
	if value == "" {
		return nil
	}
	u, err := url.Parse(value)
	if err != nil {
		return fmt.Errorf("plugin_url %q: %w", value, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("plugin_url %q must use http or https scheme", value)
	}
	if u.Host == "" {
		return fmt.Errorf("plugin_url %q is missing a host", value)
	}
	// Block link-local and cloud-metadata so the Calibre plugin URL can't
	// be used as an admin-only SSRF foot-gun (mirrors ABS / Grimmory /
	// indexer / prowlarr / downloadclient validation).
	if err := httpsec.ValidateOutboundURL(value, httpsec.PolicyService); err != nil {
		return fmt.Errorf("plugin_url %q: %w", value, err)
	}
	return nil
}

// validateSettingValue enforces per-key invariants on writes. We run this
// inline with Set (rather than a separate middleware) because the settings
// endpoint is the single place every non-auth key flows through and the
// validations are both few and cheap.
//
// An unrecognised key is refused. It used to fall off the end of the switch and
// be stored, which meant a typo like "serch.interval" saved, reported success,
// and then did nothing forever with no way to tell it apart from a setting that
// was working. Nothing in the tree writes an arbitrary key through this
// endpoint: every caller in web/src sends a literal, and the internal writers
// (the scheduler, the Audiobookshelf enumerator, telemetry, the Calibre
// importer) go straight to the settings repo and never pass through here. Reads
// and deletes are deliberately left alone, so a row an older or newer build
// wrote is still listed and can still be removed.
//
// The switch below has no default case on purpose: the registry lookup above it
// is the default, and adding a second one would only let the two disagree. Int
// keys have no case in it at all: their descriptor's Min and Max, which is what
// the Advanced tab displays, is the rule.
func validateSettingValue(key, value string) error {
	d, ok := settingDescriptorsByKey[key]
	if !ok {
		return fmt.Errorf("unknown setting key %q: bindery does not read this key, so storing it would change nothing. GET /api/v1/settings/descriptors lists every key it knows", key)
	}
	if d.Type == SettingTypeInt || key == SettingBackupSchedule {
		return validateScalarSetting(d, value)
	}
	switch key {
	case SettingHardcoverAPIToken:
		for _, r := range value {
			if r < 0x20 || r == 0x7f {
				return fmt.Errorf("hardcover.api_token contains invalid control characters")
			}
		}
	case SettingHardcoverEnhancedSeriesEnabled:
		if value == "" {
			return nil
		}
		if !strings.EqualFold(value, "true") && !strings.EqualFold(value, "false") {
			return fmt.Errorf("hardcover.enhanced_series_enabled %q is not one of: true, false", value)
		}
	case SettingCalibreLibraryPath:
		// Empty = disabled / unset; reject only when the caller provided
		// a non-empty string that doesn't resolve to an existing dir.
		if value == "" {
			return nil
		}
		if err := requireAbsolutePath(key, value); err != nil {
			return err
		}
		// No metadata.db is required: calibredb creates the library on the
		// first add, so an empty folder is a library not made yet.
		info, err := os.Stat(value)
		if err != nil {
			return fmt.Errorf("library_path %q: %w", value, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("library_path %q is not a directory", value)
		}
	case SettingCalibreBinaryPath:
		if value == "" {
			return nil
		}
		if err := requireAbsolutePath(key, value); err != nil {
			return err
		}
		info, err := os.Stat(value)
		if err != nil {
			return fmt.Errorf("binary_path %q: %w", value, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("binary_path %q is not a regular file", value)
		}
		if info.Mode()&0o111 == 0 {
			return fmt.Errorf("binary_path %q is not executable", value)
		}
	case SettingCWAIngestPath:
		// Empty = disabled. Non-empty must resolve to an existing writable
		// directory so a typo in the UI fails loudly here, not silently at
		// import time when the post-import push tries to copy.
		if value == "" {
			return nil
		}
		if err := requireAbsolutePath(key, value); err != nil {
			return err
		}
		info, err := os.Stat(value)
		if err != nil {
			return fmt.Errorf("cwa.ingest_path %q: %w (ensure the path is accessible inside the bindery container, check volume mounts)", value, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("cwa.ingest_path %q is not a directory", value)
		}
	case SettingImportSourceFolders:
		return validateImportSourceFolders(value)
	case SettingImportDropFolder, SettingImportAudiobookDropFolder:
		// Empty = feature off (or, for audiobooks, use import.drop_folder).
		// Both folders get the same check so neither can be saved pointing
		// at a path the other would refuse (#1632).
		return validateDropFolderValue(key, value)
	case SettingImportDropLayout:
		if value == "" {
			return nil
		}
		if value != "flat" && value != "templated" {
			return fmt.Errorf("import.drop_layout %q is not one of: flat, templated", value)
		}
	case SettingNamingAudiobookFileTemplate:
		// Empty disables per-file audiobook renaming (#1126). A non-empty
		// template MUST carry a {Part} token, otherwise every track flattens to
		// the same filename and all but the last are dropped. The token may
		// sit in a conditional group ("{Title}{ - Pt. Part:3}.{ext}"), which a
		// single-file audiobook drops entirely (#2900), so this asks the
		// renderer rather than looking for the substring "{Part".
		if value == "" {
			return nil
		}
		if !importer.AudiobookTemplateHasPart(value) {
			return fmt.Errorf("naming.audiobook_file_template must include a {Part} token so each track gets a unique name")
		}
	case "naming_template_audiobook":
		// Audiobook folders render {ext} empty, so a copied ebook template such
		// as "{Author} - {Title}.{ext}" makes folders named "Author - Title."
		// and uniquifying then splits one book across "Title.", "Title. (2)"
		// and so on (#3217).
		if importer.AudiobookTemplateUsesExt(value) {
			return fmt.Errorf("naming_template_audiobook names a folder, so {ext} is always empty there and would leave a trailing dot in every folder name. Remove {ext}; it belongs in the ebook template")
		}
	case SettingImportDropLinkMode:
		if value == "" {
			return nil
		}
		if value != "copy" && value != "hardlink" {
			return fmt.Errorf("import.drop_link_mode %q is not one of: copy, hardlink", value)
		}
	case SettingImportDropPairGating:
		// Boolean flag; empty or "false" = off. Only accept the two canonical
		// values so a typo can't be silently misread as truthy.
		if value == "" || value == "true" || value == "false" {
			return nil
		}
		return fmt.Errorf("import.drop_pair_gating %q is not one of: true, false", value)
	case SettingImportWriteOPFSidecar:
		// Boolean flag; empty or "false" = off (default). Only accept the two
		// canonical values so a typo can't be silently misread as truthy.
		if value == "" || value == "true" || value == "false" {
			return nil
		}
		return fmt.Errorf("import.write_opf_sidecar %q is not one of: true, false", value)
	case SettingImportExtractZip:
		// Boolean flag; empty or "false" = off (default). Only the two canonical
		// values, so a typo cannot silently turn extraction on or off.
		if value == "" || value == "true" || value == "false" {
			return nil
		}
		return fmt.Errorf("import.extract_zip %q is not one of: true, false", value)
	case SettingImportEbookContentCheck, SettingImportAudiobookContentCheck:
		return validateContentCheckValue(key, value)
	case SettingImportMode, SettingImportAudiobookMode:
		// Empty = auto for import.mode, "same as import.mode" for the
		// audiobook override (#1632). Both accept exactly the same values.
		return validateImportModeValue(key, value)
	case SettingCalibreMode:
		// Canonical values only. An empty string falls through to the
		// default (off) handled by LoadCalibreMode; anything else must
		// parse to a known mode so a typo in the UI cannot silently
		// disable the integration.
		if value == "" {
			return nil
		}
		if !calibre.Mode(value).Valid() {
			return fmt.Errorf("calibre.mode %q is not one of: off, calibredb, plugin", value)
		}
	case SettingCalibrePluginTransport:
		// Empty reads as push. Anything else must be canonical, so a typo
		// cannot quietly leave both the push worker and the bridge idle.
		if value == "" {
			return nil
		}
		if !calibre.Transport(value).Valid() {
			return fmt.Errorf("calibre.plugin_transport %q is not one of: push, pull", value)
		}
	case SettingDefaultMediaType:
		// Empty falls back to ebook at read time; only validate non-empty
		// writes so a typo in the UI can't silently disable the default.
		if value == "" {
			return nil
		}
		switch value {
		case models.MediaTypeEbook, models.MediaTypeAudiobook, models.MediaTypeBoth:
			return nil
		default:
			return fmt.Errorf("default.media_type %q is not one of: ebook, audiobook, both", value)
		}
	case SettingDefaultMediaTypeStrict, SettingAuthorMonitorOnBookAdd, SettingRequestsRemovalSelfService, SettingRequestsRemovalSelfServiceDeleteFiles:
		// Boolean flag; empty or "false" = off. Only accept the two canonical
		// values so a typo can't be misread as truthy.
		if value == "" || value == "true" || value == "false" {
			return nil
		}
		return fmt.Errorf("%s %q is not one of: true, false", key, value)
	case SettingAuthorDefaultMonitorMode:
		if value == "" {
			return nil
		}
		// "series" is per-author by definition (#810) — there is no
		// install-wide series selection that would make sense, so reject it
		// here even though IsAuthorMonitorModeValid accepts it.
		if !models.IsAuthorMonitorModeValidAsGlobalDefault(value) {
			return fmt.Errorf("author.default_monitor_mode %q is not one of: all, future, latest, none (series is per-author only)", value)
		}
	case SettingAuthorDefaultMonitorNewItems:
		if value == "" {
			return nil
		}
		if !models.IsAuthorMonitorNewItemsValid(value) {
			return fmt.Errorf("author.default_monitor_new_items %q is not one of: all, none", value)
		}
	case SettingRequestsAutoApproveDefault:
		// Only the two canonical values (or empty, meaning off), so a typo
		// cannot be misread as truthy.
		if value == "" || value == "true" || value == "false" {
			return nil
		}
		return fmt.Errorf("requests.auto_approve_default %q is not one of: true, false", value)
	case SettingMetadataPrimaryProvider:
		// Empty falls back to "openlibrary"; non-empty must be a known provider.
		// The "hardcover" value additionally requires a stored API token, which
		// this pure validator can't see — Set() enforces that separately.
		if !IsMetadataPrimaryProviderValid(value) {
			return fmt.Errorf("metadata.primary_provider %q is not one of: %s", value, strings.Join(MetadataPrimaryProviders, ", "))
		}
	case SettingMetadataAudnexRegion:
		// Empty means us. Anything else must be a marketplace audnex accepts,
		// since it answers 400 to the rest and every lookup would fail.
		if value != "" && !audnex.ValidRegion(value) {
			return fmt.Errorf("%s %q is not one of: %s", key, value, strings.Join(audnex.Regions, ", "))
		}
	case SettingMetadataEnrichersDisabled:
		// Unknown names are refused rather than dropped, like an unknown
		// primary provider, so a typo does not look saved and do nothing.
		for _, name := range ParseMetadataEnrichersDisabled(value) {
			if !IsMetadataSourceToggleName(name) {
				return fmt.Errorf("%s: %q is not one of: %s", key, name, strings.Join(MetadataSourceToggles(), ", "))
			}
		}
	case SettingCalibrePushPathRemap:
		if value == "" {
			return nil
		}
		// Same "from:to[,from:to]" grammar as BINDERY_DOWNLOAD_PATH_REMAP;
		// reject malformed pairs at save time instead of silently skipping
		// them at push time (#1346).
		if err := pathmap.Validate(value); err != nil {
			return fmt.Errorf("push_path_remap: %w", err)
		}
	case SettingCalibrePluginURL:
		return validateCalibrePluginURL(value)
	case SettingABSBaseURL:
		if value == "" {
			return nil
		}
		if _, err := abs.ValidateBaseURLSecure(value); err != nil {
			return err
		}
	case SettingABSEnabled:
		if value == "" {
			return nil
		}
		if !strings.EqualFold(value, "true") && !strings.EqualFold(value, "false") {
			return fmt.Errorf("abs.enabled %q is not one of: true, false", value)
		}
	case SettingSearchInterval:
		// Empty = unset (scheduler falls back to its built-in default).
		if value == "" {
			return nil
		}
		d, err := time.ParseDuration(value)
		if err != nil {
			return fmt.Errorf("search.interval %q is not a valid duration (e.g. 12h, 24h, 48h)", value)
		}
		if d < time.Hour {
			return fmt.Errorf("search.interval %q is too short — minimum is 1h to avoid hammering indexers", value)
		}
		if d > 168*time.Hour {
			return fmt.Errorf("search.interval %q exceeds the maximum of 168h (7 days)", value)
		}
	case SettingHardcoverSyncInterval:
		// Empty = unset (scheduler falls back to its built-in 24h default).
		// Same bounds as search.interval: below 1h a large shelf would be
		// re-walked faster than a sync completes, above a week the setting
		// stops being a cadence.
		if value == "" {
			return nil
		}
		d, err := time.ParseDuration(value)
		if err != nil {
			return fmt.Errorf("hardcover.sync_interval %q is not a valid duration (e.g. 1h, 6h, 24h)", value)
		}
		if d < time.Hour {
			return fmt.Errorf("hardcover.sync_interval %q is too short — minimum is 1h to avoid hammering the Hardcover API", value)
		}
		if d > 168*time.Hour {
			return fmt.Errorf("hardcover.sync_interval %q exceeds the maximum of 168h (7 days)", value)
		}
	case SettingLibraryScanInterval:
		// Empty = unset (scheduler falls back to its built-in 6h default).
		// Below 15m a scan of a big library would never finish before the next
		// one is due; above a week the setting stops being a cadence.
		if value == "" {
			return nil
		}
		d, err := time.ParseDuration(value)
		if err != nil {
			return fmt.Errorf("library.scan_interval %q is not a valid duration (e.g. 30m, 6h, 24h)", value)
		}
		if d < 15*time.Minute {
			return fmt.Errorf("library.scan_interval %q is too short, the minimum is 15m", value)
		}
		if d > 168*time.Hour {
			return fmt.Errorf("library.scan_interval %q exceeds the maximum of 168h (7 days)", value)
		}
	case SettingSeriesMonitoringInterval:
		// Same bounds and meaning as authors.discovery.interval: unset and
		// "off" are off, a duration from 24h to 720h turns it on.
		if value == "" || value == "off" {
			return nil
		}
		d, err := time.ParseDuration(value)
		if err != nil {
			return fmt.Errorf("series.monitoring.interval %q is not off or a valid duration (e.g. 24h, 168h, 720h)", value)
		}
		if d < 24*time.Hour {
			return fmt.Errorf("series.monitoring.interval %q is too short, the minimum is 24h", value)
		}
		if d > 720*time.Hour {
			return fmt.Errorf("series.monitoring.interval %q exceeds the maximum of 720h (30 days)", value)
		}
	case SettingAuthorDiscoveryInterval:
		// Empty = unset, which means off, as does "off" itself. Below a day
		// every author would be re-checked faster than a provider's cache
		// turns over, above 30 days it stops being a cadence.
		if value == "" || value == "off" {
			return nil
		}
		d, err := time.ParseDuration(value)
		if err != nil {
			return fmt.Errorf("authors.discovery.interval %q is not off or a valid duration (e.g. 24h, 168h, 720h)", value)
		}
		if d < 24*time.Hour {
			return fmt.Errorf("authors.discovery.interval %q is too short, the minimum is 24h", value)
		}
		if d > 720*time.Hour {
			return fmt.Errorf("authors.discovery.interval %q exceeds the maximum of 720h (30 days)", value)
		}
	}
	return validateImportTagSetting(key, value)
}

func (h *SettingsHandler) Delete(w http.ResponseWriter, r *http.Request) {
	key := chi.URLParam(r, "key")
	if isSecretSetting(key) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "this secret setting cannot be deleted through the generic settings API"})
		return
	}
	// Deleting a service URL unbinds its credentials, or a later PUT of a new
	// URL would find the old key still saved and send it there.
	if _, err := clearCredentialsOnURLChange(r.Context(), h.settings, key, ""); err != nil {
		writeServerError(w, r, err)
		return
	}
	if err := h.settings.Delete(r.Context(), key); err != nil {
		writeServerError(w, r, err)
		return
	}
	// Deleting metadata.primary_provider puts the default back in force, so
	// the providers are rebuilt here too. 204 has no body to report it in;
	// the hook logs a failure.
	h.runChangeHook(r.Context(), key)
	w.WriteHeader(http.StatusNoContent)
}
