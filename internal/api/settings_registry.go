package api

import (
	"fmt"
	"sort"
	"strconv"

	"github.com/vavallee/bindery/internal/abs"
	"github.com/vavallee/bindery/internal/backup"
	"github.com/vavallee/bindery/internal/importer"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/metadata/audnex"
)

// SettingType is the shape of a stored setting value. Every value in the
// settings table is a string on the wire and in SQLite, so the type is what a
// client needs to render the right control and what the operator needs to know
// before typing into it.
type SettingType string

const (
	// SettingTypeString is free text with no further structure.
	SettingTypeString SettingType = "string"
	// SettingTypeBool stores the literal "true" or "false". Most boolean keys
	// also accept the empty string, which reads back as the default.
	SettingTypeBool SettingType = "bool"
	// SettingTypeInt stores a decimal integer, bounded by Min and Max when set.
	SettingTypeInt SettingType = "int"
	// SettingTypeDuration stores a Go duration string such as "12h", bounded by
	// Min and Max when set.
	SettingTypeDuration SettingType = "duration"
	// SettingTypeEnum stores one of the values listed in Values.
	SettingTypeEnum SettingType = "enum"
)

// SettingState says what Bindery actually does with a stored value. It exists
// because "the key is accepted" and "the key does something" are two different
// facts, and conflating them is how this project ends up with settings that
// look configured and change nothing.
type SettingState string

const (
	// SettingStateActive means some code path reads the value and behaves
	// differently because of it. This is the only state a client should offer
	// as an editable control.
	SettingStateActive SettingState = "active"

	// SettingStateInternal means Bindery writes the value itself and reads it
	// back as its own bookkeeping: resume checkpoints, last run timestamps,
	// one shot guards, cached job state. The value is real and load bearing,
	// but it is not a knob, and hand editing it corrupts whatever wrote it.
	SettingStateInternal SettingState = "internal"

	// SettingStateInert means the key is still accepted and still stored, and
	// nothing reads it. It is kept so an existing row does not turn into an
	// unknown key on upgrade, and so a client that has always sent it keeps
	// working, but setting it has no effect on anything.
	//
	// This state is the whole reason the registry carries a state field rather
	// than assuming every known key is live. PR #2421 pulled the quality
	// profile Cutoff and UpgradeAllowed controls out of the UI because no code
	// path read them, while the model, the SELECT and the wire format all kept
	// the fields for compatibility. A registry without an inert state invites
	// the next generic settings screen to put exactly those controls back.
	//
	// Anything marked inert here MUST NOT be rendered as an editable control.
	// Show it, label it as doing nothing, and let the operator delete the row.
	SettingStateInert SettingState = "inert"
)

// SettingDescriptor describes one settings key: what it holds, what it defaults
// to, what values it accepts, whether a change needs a restart, and whether
// Bindery reads it at all.
//
// Secret, AdminOnly and Writable are not declared per key. They are filled in
// from isSecretSetting, isAdminOnlySetting and isWritableSecretSetting when the
// registry is served, so a descriptor can never claim a gate that the handler
// does not enforce.
type SettingDescriptor struct {
	Key  string      `json:"key"`
	Type SettingType `json:"type"`
	// Default is the value Bindery behaves as if the key held when the row is
	// absent or empty, written in the same string form the key is stored in.
	Default string `json:"default"`
	// Values enumerates the accepted values of an enum key, in the order a UI
	// should present them.
	Values []string `json:"values,omitempty"`
	// Min and Max bound an int or duration key, in the same string form as the
	// value. Empty means unbounded on that side.
	Min string `json:"min,omitempty"`
	Max string `json:"max,omitempty"`
	// Description is one line of plain text explaining what the key does.
	Description string `json:"description"`
	// RestartRequired is true when Bindery reads the key once at startup, so a
	// change is stored immediately and changes nothing until the next restart.
	RestartRequired bool         `json:"restartRequired"`
	State           SettingState `json:"state"`

	// Secret is true when the value never travels back over the settings API,
	// not even to an admin.
	Secret bool `json:"secret"`
	// AdminOnly is true when only an admin may read the value.
	AdminOnly bool `json:"adminOnly"`
	// Writable is true when PUT /api/v1/setting/{key} accepts the key. Secrets
	// that have a dedicated settings screen of their own are refused there.
	Writable bool `json:"writable"`
}

// settingDescriptors is the registry: every settings key Bindery knows about.
//
// Keeping this list complete is what lets PUT /api/v1/setting/{key} refuse a
// key it does not recognise instead of storing a typo forever, so a new
// settings key is not finished until it has an entry here. The tests check that
// every Setting* constant in this package is listed and that every key the web
// UI writes resolves, which is the guard against a half added key.
//
// Ordering is by area, then by key, and is not significant: SettingDescriptors
// sorts before returning.
var settingDescriptors = []SettingDescriptor{
	// Scheduled database backups (#4425).
	{
		Key: SettingBackupSchedule, Type: SettingTypeEnum, Default: backup.ScheduleOff,
		Values:      []string{backup.ScheduleOff, backup.ScheduleDaily, backup.ScheduleWeekly},
		Description: "How often Bindery backs up its database on its own. A change applies within an hour, without a restart.",
		State:       SettingStateActive,
	},
	{
		Key: SettingBackupKeep, Type: SettingTypeInt, Default: strconv.Itoa(backup.DefaultKeep), Min: "1", Max: strconv.Itoa(backup.MaxKeep),
		Description: "How many scheduled backups are kept; older scheduled ones are deleted. Manual and safety backups are never deleted.",
		State:       SettingStateActive,
	},

	// Library and metadata defaults.
	{
		Key: SettingDefaultMediaType, Type: SettingTypeEnum, Default: "ebook",
		Values:      []string{"ebook", "audiobook", "both"},
		Description: "Media type given to authors added without an explicit one.",
		State:       SettingStateActive,
	},
	{
		Key: SettingDefaultMediaTypeStrict, Type: SettingTypeBool, Default: "false",
		Description: "Narrow or skip catalogue books that do not match the default media type, instead of accumulating rows that can never be grabbed.",
		State:       SettingStateActive,
	},
	{
		Key: SettingAuthorDefaultMonitorMode, Type: SettingTypeEnum, Default: "all",
		Values:      []string{"all", "future", "latest", "none"},
		Description: "Which books are monitored on authors added without an explicit monitor mode. The per author \"series\" mode has no install wide meaning and is refused here.",
		State:       SettingStateActive,
	},
	{
		Key: SettingAuthorDefaultMonitorLatestCount, Type: SettingTypeInt, Default: "1", Min: "1",
		Description: "How many recent books \"latest\" monitors, for authors added without an explicit count.",
		State:       SettingStateActive,
	},
	{
		Key: SettingAuthorDefaultMonitorNewItems, Type: SettingTypeEnum, Default: "all",
		Values:      []string{"all", "none"},
		Description: "Whether a metadata refresh may add books it newly discovers, for authors added without an explicit monitor new items choice. Authors that already exist keep their own value.",
		State:       SettingStateActive,
	},
	{
		Key: SettingAuthorMonitorOnBookAdd, Type: SettingTypeBool, Default: "false",
		Description: "Monitor an author created because a person added one of their books (Add Book, Add by hand, an approved request), so scheduled searches cover that book. Such an author is set not to add newly discovered books, whatever author.default_monitor_new_items says. Imports, the Add Author dialog and existing authors are not affected.",
		State:       SettingStateActive,
	},
	{
		Key: SettingAuthorDefaultQualityProfileID, Type: SettingTypeInt, Default: "", Min: "1",
		Description: "quality_profiles.id given to authors added without a quality profile. Empty means none, and an author with no quality profile accepts every format at grab and at import. A deleted profile is treated as empty.",
		State:       SettingStateActive,
	},
	{
		Key: SettingAuthorDefaultMetadataProfileID, Type: SettingTypeInt, Default: "", Min: "1",
		Description: "metadata_profiles.id given to authors added without a metadata profile, and used for any author whose own profile was deleted. Empty means the first profile that exists.",
		State:       SettingStateActive,
	},
	{
		Key: SettingRequestsMaxPendingPerUser, Type: SettingTypeInt, Default: "25", Min: "1", Max: "10000",
		Description: "How many requests one requester may have waiting for an admin's decision. Further requests answer 429 until some are decided.",
		State:       SettingStateActive,
	},
	{
		Key: SettingRequestsAutoApproveDefault, Type: SettingTypeBool, Default: "false",
		Description: "Approve requests without an admin for every requester account that has no auto approve setting of its own. Admin and user accounts are not covered, and an account set to Always or Never ignores this. Requests for books already in the catalogue auto approve too, except books an admin excluded or skipped, which wait for a person. requests.max_pending_per_user still caps how many auto approve each day.",
		State:       SettingStateActive,
	},
	{
		Key: SettingRequestsRemovalSelfService, Type: SettingTypeBool, Default: "false",
		Description: "Requesters can remove books they requested without approval. A removal request then approves itself when the book came into the library through the asking account's own approved request and no other account asked for it. A request that only added a format to a book already in the library does not count, nor does any request approved before this setting existed. Every other removal request still waits for an admin. requests.max_pending_per_user caps how many approve themselves each day, counted together with auto approved adds.",
		State:       SettingStateActive,
	},
	{
		Key: SettingRequestsRemovalSelfServiceDeleteFiles, Type: SettingTypeBool, Default: "false",
		Description: "Also delete the book's files when a removal request approves itself under requests.removal_self_service. Off, only the library record is removed and the files stay on disk. An admin approving a removal chooses each time and is not affected.",
		State:       SettingStateActive,
	},
	{
		Key: SettingDefaultLibraryRootFolderID, Type: SettingTypeInt, Default: "", Min: "1",
		Description: "root_folder.id used as the library path for authors with no root folder of their own. Empty falls back to BINDERY_LIBRARY_DIR.",
		State:       SettingStateActive,
	},
	{
		Key: SettingDefaultAudiobookRootFolderID, Type: SettingTypeInt, Default: "", Min: "1",
		Description: "root_folder.id used as the audiobook path for authors with no audiobook root folder of their own. Empty falls back to BINDERY_AUDIOBOOK_DIR, then BINDERY_LIBRARY_DIR.",
		State:       SettingStateActive,
	},
	{
		Key: SettingMetadataPrimaryProvider, Type: SettingTypeEnum, Default: "openlibrary",
		Values:      MetadataPrimaryProviders,
		Description: "Provider that decides what an author catalogue looks like. The others stay wired as enrichers. Selecting hardcover requires a stored Hardcover API token. A change applies to the next metadata lookup, without a restart.",
		State:       SettingStateActive,
	},
	{
		Key: SettingMetadataAuthorWikidata, Type: SettingTypeBool, Default: "false",
		Description: "Fill an author's missing photo and bio from Wikimedia Commons and Wikipedia, found on Wikidata by the author's authority ID (NORAF, GND, BnF or OpenLibrary), never by name. Off by default: while off, Wikimedia is sent no request. A change applies to the next metadata lookup, without a restart.",
		State:       SettingStateActive,
	},
	{
		Key: SettingMetadataBookRanobeDB, Type: SettingTypeBool, Default: "false",
		Description: "Give light novels their official English title from RanobeDB. It applies to books added after it is switched on, and existing books keep their titles. A title is written only when RanobeDB has a clear best match with the same volume numbers and a matching author, and never over a locked title. Two requests per book, paced to RanobeDB's 60 a minute. Off by default: while off, RanobeDB is sent no request. A change applies to the next metadata lookup, without a restart.",
		State:       SettingStateActive,
	},
	{
		Key: SettingMetadataAudnexRegion, Type: SettingTypeEnum, Default: audnex.DefaultRegion,
		Values:      audnex.Regions,
		Description: "Audible marketplace audnex looks an ASIN up in: us, ca, uk, au, fr, de, jp, it, in or es. An ASIN sold only on another marketplace is a 404 in the US one, so set this to the marketplace your audiobooks come from. Only one marketplace is asked, with no fallback to the others. A change applies to the next metadata lookup, without a restart.",
		State:       SettingStateActive,
	},
	{
		Key: SettingMetadataEnrichersDisabled, Type: SettingTypeString, Default: "",
		Description: "Comma separated metadata enrichers to turn off: any of openlibrary, hardcover, googlebooks, dnb, plus the audiobook sources audible (Audible catalogue) and audnex. Empty leaves all on. The primary provider is never turned off, so naming it is ignored. A disabled enricher is no longer used as an enricher (Hardcover can still be reached by its list sync, recommendations and series features), and a disabled audible or audnex is never asked. A change applies to the next metadata lookup, without a restart.",
		State:       SettingStateActive,
	},
	{
		Key: "search.preferredLanguage", Type: SettingTypeString, Default: "",
		Description: "Preferred release language, used to rank search results and to build the recommendation taste profile. Empty means no preference.",
		State:       SettingStateActive,
	},

	{
		Key: indexer.SettingRejectWords, Type: SettingTypeString, Default: "",
		Description: "Words and phrases, separated by commas or new lines, that reject a release whose title contains them, for example Graphic Audio, Full Cast. Matching ignores case, accents on Latin letters (é matches e) and separators (dots, dashes, underscores) and works on whole words only, so cast does not reject Broadcast. Plain text, no patterns. An entry made only of the wanted book's own title or author words is not applied to that book, so Cast does not drop Cast Away but Full Cast still does. A rejected release shows in the Filtered section of the book page and can still be grabbed by hand. Empty rejects nothing. Applies to automatic and interactive search, without a restart.",
		State:       SettingStateActive,
	},

	// Scheduler cadences and job tuning.
	{
		Key: SettingSearchInterval, Type: SettingTypeDuration, Default: "12h", Min: "1h", Max: "168h",
		Description:     "How often the scheduler searches for wanted books.",
		RestartRequired: true,
		State:           SettingStateActive,
	},
	{
		Key: SettingHardcoverSyncInterval, Type: SettingTypeDuration, Default: "24h", Min: "1h", Max: "168h",
		Description:     "How often Hardcover import lists are synced.",
		RestartRequired: true,
		State:           SettingStateActive,
	},
	{
		Key: SettingLibraryScanInterval, Type: SettingTypeDuration, Default: "6h", Min: "15m", Max: "168h",
		Description:     "How often the library is scanned for new and changed files. The Scan Library button on Settings, Storage runs one right away.",
		RestartRequired: true,
		State:           SettingStateActive,
	},
	{
		Key: SettingAuthorDiscoveryInterval, Type: SettingTypeDuration, Default: "off", Min: "24h", Max: "720h",
		Description: "How often each monitored author's catalogue is checked for new books. Unset and \"off\" both mean no scheduled discovery; store a duration to turn it on.",
		State:       SettingStateActive,
	},
	{
		Key: SettingSeriesMonitoringInterval, Type: SettingTypeDuration, Default: "off", Min: "24h", Max: "720h",
		Description: "How often each monitored series is checked against its Hardcover catalogue and new books are added. Unset and \"off\" both mean no scheduled checking; store a duration to turn it on.",
		State:       SettingStateActive,
	},
	{
		Key: "stall.timeout_minutes", Type: SettingTypeInt, Default: "120", Min: "1", Max: "43200",
		Description: "How long a download may sit in downloading before it is failed, blocklisted and searched for again.",
		State:       SettingStateActive,
	},
	{
		Key: "log.retention_days", Type: SettingTypeInt, Default: "14", Min: "1", Max: "365",
		Description: "How many days of log entries the daily trim job keeps.",
		State:       SettingStateActive,
	},
	{
		Key: SettingProwlarrSearchTimeoutSeconds, Type: SettingTypeInt, Default: "60", Min: "1", Max: "3600",
		Description: "HTTP timeout for Prowlarr searches and syncs.",
		State:       SettingStateActive,
	},
	{
		Key: SettingSlskdSearchWaitSeconds, Type: SettingTypeInt, Default: "45", Min: "5", Max: "50",
		Description: "How many seconds an interactive search waits for slskd (Soulseek) before it stops the search and uses the results peers had sent so far. slskd collects answers for up to 15 seconds of that. Raise it when slskd is slow or often busy with another search. On the book page and the Search page only the separate Soulseek request waits that long, so indexer results are not held up. The Wanted page search and API clients that wait for both are delayed by up to this long, and by up to this plus 13 seconds when slskd hangs. Keep it at 45 or less behind a reverse proxy with a 60 second read timeout (the nginx default). Values above 45 need a longer proxy timeout.",
		State:       SettingStateActive,
	},
	{
		Key: importer.SettingSlskdQueueStallMinutes, Type: SettingTypeInt, Default: "30", Min: "5", Max: "1440",
		Description: "How many minutes a Soulseek download may sit queued, or starting, with nothing moving before Bindery cancels it in slskd and fails it so you can pick another result. A peer's upload queue can hold a request for hours, so raise it for busy peers. A download that is transferring has its own fixed limit of 10 minutes without a new byte. Applies to every slskd client.",
		State:       SettingStateActive,
	},
	{
		Key: "autoGrab.enabled", Type: SettingTypeBool, Default: "true",
		Description: "Grab the best matching release automatically when a search finds one. Set to false to leave every decision to the operator.",
		State:       SettingStateActive,
	},
	{
		Key: "recommendations.enabled", Type: SettingTypeBool, Default: "false",
		Description: "Build recommendations from the library on a schedule.",
		State:       SettingStateActive,
	},
	{
		Key: "telemetry.enabled", Type: SettingTypeBool, Default: "true",
		Description: "Send the anonymous install ping. BINDERY_TELEMETRY_DISABLED=true opts out before any setting exists.",
		State:       SettingStateActive,
	},

	// Import placement and naming.
	{
		Key: SettingImportMode, Type: SettingTypeEnum, Default: "auto",
		Values:      importModeValues,
		Description: "How a finished download reaches the library. auto hardlinks when source and destination share a filesystem and copies otherwise, so seeding survives.",
		State:       SettingStateActive,
	},
	{
		Key: SettingImportAudiobookMode, Type: SettingTypeEnum, Default: "",
		Values:      importModeValues,
		Description: "Import mode for audiobooks only. Empty uses import.mode for both formats; set it to send audiobooks somewhere else, such as copy into the Audiobookshelf library while ebooks go external to Calibre-Web-Automated.",
		State:       SettingStateActive,
	},
	{
		Key: SettingImportAudiobookContentCheck, Type: SettingTypeEnum, Default: "warn",
		Values:      contentCheckValues,
		Description: "Read the audio tags of a downloaded audiobook and compare them with the book it was grabbed for. warn imports it and records the other books found on the History event and webhook, block refuses the download and blocklists the release, off skips the check and reads no tags. Match to book and manual import always skip it.",
		State:       SettingStateActive,
	},
	{
		Key: SettingImportAudiobookDropFolder, Type: SettingTypeString, Default: "",
		Description: "Drop folder for audiobooks when their import mode is external. Must exist inside the container. Empty uses import.drop_folder.",
		State:       SettingStateActive,
	},
	{
		Key: SettingImportAudiobookFlattenMultiDisc, Type: SettingTypeBool, Default: "false",
		Description: "Flatten a multi disc audiobook download into one Part sequence on import. Only ever runs in copy or hardlink mode.",
		State:       SettingStateActive,
	},
	{
		Key: SettingImportEbookContentCheck, Type: SettingTypeEnum, Default: "warn",
		Values:      contentCheckValues,
		Description: "Compare a downloaded EPUB's own title and author with the book it was grabbed for. warn imports it and records the mismatch on the History event and webhook, block refuses the download and blocklists the release, off skips the check. Match to book and manual import always skip it.",
		State:       SettingStateActive,
	},
	{
		Key: SettingImportSourceFolders, Type: SettingTypeString, Default: "",
		Description: "Extra folders Import, From a folder may browse and import from, one absolute path per line. Each must exist inside the container. They are never a library root, no author is filed there and no library scan walks them. Bindery writes no new files there, but import.mode=move removes imported files from them; mount a folder read only to make a move fail instead of delete. At most 32 paths.",
		State:       SettingStateActive,
	},
	{
		Key: SettingImportDropFolder, Type: SettingTypeString, Default: "",
		Description: "Directory an external mode import hands finished downloads to. Must exist inside the container. Empty disables the handoff.",
		State:       SettingStateActive,
	},
	{
		Key: importer.SettingImportTag, Type: SettingTypeString, Default: "",
		Description: "Add one tag to the matching download after a library scan confirms an external import. Requires a client that supports tagging and has removal after import off. Leave blank to disable.",
		State:       SettingStateActive,
	},
	{
		Key: SettingImportDropLayout, Type: SettingTypeEnum, Default: "flat",
		Values:      []string{"flat", "templated"},
		Description: "Whether the drop folder gets a flat named file or the full author and title folder structure.",
		State:       SettingStateActive,
	},
	{
		Key: SettingImportDropLinkMode, Type: SettingTypeEnum, Default: "copy",
		Values:      []string{"copy", "hardlink"},
		Description: "Whether the drop folder gets a copy or a hardlink. The source is never moved, so the download keeps seeding.",
		State:       SettingStateActive,
	},
	{
		Key: SettingImportDropPairGating, Type: SettingTypeBool, Default: "false",
		Description: "For books wanted in both formats, hold the first format that arrives until its sibling is ready so a paired reader tool ingests them together.",
		State:       SettingStateActive,
	},
	{
		Key: SettingImportDropPairGatingTimeoutHours, Type: SettingTypeInt, Default: "72", Min: "1",
		Description: "How long a held format waits for its sibling before it is dropped alone.",
		State:       SettingStateActive,
	},
	{
		Key: SettingImportWriteOPFSidecar, Type: SettingTypeBool, Default: "false",
		Description: "Write a Calibre style metadata.opf next to each imported book (and refresh it on Reorganize), carrying Bindery's own canonical metadata regardless of what the source file's embedded tags say.",
		State:       SettingStateActive,
	},
	{
		Key: SettingImportExtractZip, Type: SettingTypeBool, Default: "false",
		Description: "Off by default. Unpack the .zip a SABnzbd or NZBGet job leaves behind, inside Bindery's download folders only, then import the book. RAR and 7z are not unpacked.",
		State:       SettingStateActive,
	},
	{
		Key: "naming.bookTemplate", Type: SettingTypeString, Default: "",
		Description: "Path template for imported ebooks. Empty uses the built in default.",
		State:       SettingStateActive,
	},
	{
		Key: "naming_template", Type: SettingTypeString, Default: "",
		Description: "Original backend only spelling of naming.bookTemplate, still read as a fallback for hand seeded values.",
		State:       SettingStateActive,
	},
	{
		Key: "naming_template_audiobook", Type: SettingTypeString, Default: "",
		Description: "Path template for imported audiobook folders. Empty uses the built in default.",
		State:       SettingStateActive,
	},
	{
		Key: SettingNamingAudiobookFileTemplate, Type: SettingTypeString, Default: "",
		Description: "Per track audiobook filename template. Must carry a {Part} token or every track collapses onto one filename. Empty preserves the download layout.",
		State:       SettingStateActive,
	},
	{
		Key: SettingCWAIngestPath, Type: SettingTypeString, Default: "",
		Description: "Calibre Web Automated ingest directory that every successful ebook import is copied into. Audiobooks are not mirrored. Empty disables the mirror.",
		State:       SettingStateActive,
	},

	// Calibre.
	{
		Key: SettingCalibreMode, Type: SettingTypeEnum, Default: "off",
		Values:      []string{"off", "calibredb", "plugin"},
		Description: "How imports reach Calibre: not at all, by shelling out to calibredb, or through the Bindery Calibre plugin.",
		State:       SettingStateActive,
	},
	{
		Key: SettingCalibreEnabled, Type: SettingTypeBool, Default: "false",
		Description: "Pre mode boolean toggle, still read so an install that upgraded from v0.8.0 and never picked a mode keeps working. New installs set calibre.mode instead.",
		State:       SettingStateActive,
	},
	{
		Key: SettingCalibreLibraryPath, Type: SettingTypeString, Default: "",
		Description: "Path to the Calibre library directory as seen from inside the Bindery container. Must be an existing directory.",
		State:       SettingStateActive,
	},
	{
		Key: SettingCalibreBinaryPath, Type: SettingTypeString, Default: "",
		Description: "Path to the calibredb executable. Must be an existing executable file.",
		State:       SettingStateActive,
	},
	{
		Key: SettingCalibrePluginURL, Type: SettingTypeString, Default: "",
		Description: "Base URL of the Bindery Calibre plugin. Must be http or https, and link local and cloud metadata addresses are refused.",
		State:       SettingStateActive,
	},
	{
		Key: SettingCalibrePluginAPIKey, Type: SettingTypeString, Default: "",
		Description: "API key the Calibre plugin expects. Stored but never read back over the settings API.",
		State:       SettingStateActive,
	},
	{
		Key: SettingCalibrePluginTransport, Type: SettingTypeEnum, Default: "push",
		Values:      []string{"push", "pull"},
		Description: "In plugin mode, which side connects: push has Bindery send books to the plugin, pull has the plugin fetch them from Bindery's /bridge/v1 routes using the plugin API key.",
		State:       SettingStateActive,
	},
	{
		Key: SettingCalibrePushPathRemap, Type: SettingTypeString, Default: "",
		Description: "Path rewrites applied before pushing to Calibre, in from:to[,from:to] form, for when Bindery and Calibre mount the library at different paths.",
		State:       SettingStateActive,
	},
	{
		Key: SettingCalibreSyncOnStartup, Type: SettingTypeBool, Default: "false",
		Description:     "Run a Calibre library sync when Bindery starts.",
		RestartRequired: true,
		State:           SettingStateActive,
	},
	{
		Key: SettingCalibreLibraryImportEnabled, Type: SettingTypeBool, Default: "false",
		Description: "Allow importing an existing Calibre library into Bindery.",
		State:       SettingStateActive,
	},
	{
		Key: "backfill.asin_case_rev", Type: SettingTypeInt, Default: "0",
		Description: "Revision of the ASIN case fold normalizer the startup backfill last ran at (isbnutil.NormalizeASINRev). Bindery compares it with the current revision at every start and re-runs the backfill only when they differ. Removing the row is harmless but makes the next start repeat the backfill once.",
		State:       SettingStateInternal,
	},
	{
		Key: "backfill.book_sort_key_rev", Type: SettingTypeInt, Default: "0",
		Description: "Revision of the book sort key normalizer the startup backfill last ran at (the book sort key normalizer). Bindery compares it with the current revision at every start and re-runs the backfill only when they differ. Removing the row is harmless but makes the next start repeat the backfill once.",
		State:       SettingStateInternal,
	},
	{
		Key: "backfill.dedup_key_rev", Type: SettingTypeInt, Default: "0",
		Description: "Revision of the book dedup key normalizer the startup backfill last ran at (CanonicalDedupKeyRev). Bindery compares it with the current revision at every start and re-runs the backfill only when they differ. Removing the row is harmless but makes the next start repeat the backfill once.",
		State:       SettingStateInternal,
	},
	{
		Key: "backfill.book_file_format_rev", Type: SettingTypeInt, Default: "0",
		Description: "Revision of the audio file labelling rule the startup backfill last ran at. Bindery compares it with the current revision at every start and re-runs the backfill only when they differ. Removing the row is harmless but makes the next start repeat the backfill once.",
		State:       SettingStateInternal,
	},
	{
		Key: "backfill.ol_duplicate_title_rev", Type: SettingTypeInt, Default: "0",
		Description: "Revision of the rule that strips OpenLibrary's \"(Duplicate of OL...)\" note from book titles, as the startup backfill last ran it. Bindery compares it with the current revision at every start and re-runs the backfill only when they differ. Removing the row is harmless but makes the next start repeat the backfill once.",
		State:       SettingStateInternal,
	},
	{
		Key: "backfill.file_language_rev", Type: SettingTypeInt, Default: "0",
		Description: "Set to 1 once the one-off pass that fills an empty book language from its tracked ebook file has run after an upgrade. Bindery checks it at every start and skips the pass when it is set. Removing the row is harmless but makes the next start repeat the pass once.",
		State:       SettingStateInternal,
	},
	{
		Key: "backfill.language_code_rev", Type: SettingTypeInt, Default: "0",
		Description: "Revision of the language code normalizer the startup backfill last ran at (models.NormalizeLanguageCodeRev). Bindery compares it with the current revision at every start and re-runs the backfill only when they differ. Removing the row is harmless but makes the next start repeat the backfill once.",
		State:       SettingStateInternal,
	},
	{
		Key: "backfill.search_key_rev", Type: SettingTypeInt, Default: "0",
		Description: "Revision of the search key normalizer the startup backfill last ran at (the search key normalizer). Bindery compares it with the current revision at every start and re-runs the backfill only when they differ. Removing the row is harmless but makes the next start repeat the backfill once.",
		State:       SettingStateInternal,
	},
	{
		Key: "backfill.sort_key_rev", Type: SettingTypeInt, Default: "0",
		Description: "Revision of the author sort key normalizer the startup backfill last ran at (the author sort key normalizer). Bindery compares it with the current revision at every start and re-runs the backfill only when they differ. Removing the row is harmless but makes the next start repeat the backfill once.",
		State:       SettingStateInternal,
	},
	{
		Key: "calibre.last_import_at", Type: SettingTypeString, Default: "",
		Description: "RFC3339 timestamp of the last Calibre library import, written by the importer and shown on the Calibre settings tab.",
		State:       SettingStateInternal,
	},
	// The telemetry funnel anchors. internal/telemetry/funnel.go stamps each
	// of these once with SetIfAbsent, straight on the settings repo, and the
	// daily ping turns them into day offsets. They never pass through the
	// write handler, so refusing unknown keys does not touch them, but they
	// are real rows in the settings table: leaving them undescribed would
	// have an Advanced tab tell an operator that Bindery does not recognise
	// its own bookkeeping, which is the class of wrong answer this registry
	// exists to remove.
	{
		Key: "telemetry.install_created_at", Type: SettingTypeString, Default: "",
		Description: "RFC3339 timestamp the install ID was first generated. Anchors the day offsets in funnel telemetry.",
		State:       SettingStateInternal,
	},
	{
		Key: "funnel.first_indexer_at", Type: SettingTypeString, Default: "",
		Description: "RFC3339 timestamp of the first indexer added, stamped once for funnel telemetry.",
		State:       SettingStateInternal,
	},
	{
		Key: "funnel.first_client_at", Type: SettingTypeString, Default: "",
		Description: "RFC3339 timestamp of the first download client added, stamped once for funnel telemetry.",
		State:       SettingStateInternal,
	},
	{
		Key: "funnel.first_author_at", Type: SettingTypeString, Default: "",
		Description: "RFC3339 timestamp of the first author added, stamped once for funnel telemetry.",
		State:       SettingStateInternal,
	},
	{
		Key: "funnel.first_grab_at", Type: SettingTypeString, Default: "",
		Description: "RFC3339 timestamp of the first grab, derived from history on first sight and then pinned for funnel telemetry.",
		State:       SettingStateInternal,
	},
	{
		Key: "funnel.first_import_at", Type: SettingTypeString, Default: "",
		Description: "RFC3339 timestamp of the first import, derived from history on first sight and then pinned for funnel telemetry.",
		State:       SettingStateInternal,
	},
	{
		Key: "calibre.drop_folder_path", Type: SettingTypeString, Default: "",
		Description: "Watch directory for the Calibre drop folder mode that PR #207 removed. Migration 011 still seeds it empty on every install and nothing has read it since.",
		State:       SettingStateInert,
	},

	// Audiobookshelf.
	{
		Key: SettingABSBaseURL, Type: SettingTypeString, Default: "",
		Description: "Base URL of the Audiobookshelf server.",
		State:       SettingStateActive,
	},
	{
		Key: SettingABSAPIKey, Type: SettingTypeString, Default: "",
		Description: "Audiobookshelf API token. Written by the Audiobookshelf settings screen, never returned.",
		State:       SettingStateActive,
	},
	{
		Key: SettingABSEnabled, Type: SettingTypeBool, Default: "false",
		Description: "Whether the Audiobookshelf integration is active.",
		State:       SettingStateActive,
	},
	{
		Key: SettingABSLabel, Type: SettingTypeString, Default: "",
		Description: "Display name for this Audiobookshelf server in the UI.",
		State:       SettingStateActive,
	},
	{
		Key: SettingABSLibraryID, Type: SettingTypeString, Default: "",
		Description: "First selected Audiobookshelf library, kept alongside abs.library_ids for callers that predate multi library selection.",
		State:       SettingStateActive,
	},
	{
		Key: SettingABSLibraryIDs, Type: SettingTypeString, Default: "[]",
		Description: "JSON array of the Audiobookshelf library IDs to import from.",
		State:       SettingStateActive,
	},
	{
		Key: SettingABSPathRemap, Type: SettingTypeString, Default: "",
		Description: "Path rewrites applied to Audiobookshelf file paths, in from:to[,from:to] form.",
		State:       SettingStateActive,
	},
	{
		Key: abs.SettingABSImportCheckpoint, Type: SettingTypeString, Default: "",
		Description: "JSON resume point for an interrupted Audiobookshelf import, written by the enumerator every few hundred items.",
		State:       SettingStateInternal,
	},
	{
		Key: abs.SettingABSLastImportAt, Type: SettingTypeString, Default: "",
		Description: "RFC3339 timestamp written after each Audiobookshelf import. Nothing reads it: unlike calibre.last_import_at it never grew a display.",
		State:       SettingStateInert,
	},

	// BookOrbit import.
	{
		Key: SettingBookOrbitBaseURL, Type: SettingTypeString, Default: "",
		Description: "Base URL of the BookOrbit server to import from.",
		State:       SettingStateActive,
	},
	{
		Key: SettingBookOrbitAPIKey, Type: SettingTypeString, Default: "",
		Description: "BookOrbit API key. Written by the BookOrbit import screen, never returned.",
		State:       SettingStateActive,
	},
	{
		Key: SettingBookOrbitLibraryIDs, Type: SettingTypeString, Default: "[]",
		Description: "JSON array of the BookOrbit library IDs to import from.",
		State:       SettingStateActive,
	},
	{
		Key: SettingBookOrbitPathRemap, Type: SettingTypeString, Default: "",
		Description: "Path rewrites applied to BookOrbit file paths, in from:to[,from:to] form.",
		State:       SettingStateActive,
	},
	{
		Key: SettingBookOrbitPublicURL, Type: SettingTypeString, Default: "",
		Description: "Address a browser uses to reach BookOrbit, for the Open in BookOrbit link on the book page. Empty means the base URL. Only http and https are accepted.",
		State:       SettingStateActive,
	},

	// Hardcover.
	{
		Key: SettingHardcoverAPIToken, Type: SettingTypeString, Default: "",
		Description: "Hardcover API token. Every Hardcover query is authenticated, search included. Stored but never read back over the settings API.",
		State:       SettingStateActive,
	},
	{
		Key: SettingHardcoverEnhancedSeriesEnabled, Type: SettingTypeBool, Default: "false",
		Description: "Use the enhanced Hardcover series API. Also needs a stored token and the enhanced Hardcover build flag.",
		State:       SettingStateActive,
	},

	// Grimmory.
	{
		Key: SettingGrimmoryEnabled, Type: SettingTypeBool, Default: "false",
		Description: "Whether finished imports are pushed to Grimmory.",
		State:       SettingStateActive,
	},
	{
		Key: SettingGrimmoryBaseURL, Type: SettingTypeString, Default: "",
		Description: "Base URL of the Grimmory server.",
		State:       SettingStateActive,
	},
	{
		Key: SettingGrimmoryAPIKey, Type: SettingTypeString, Default: "",
		Description: "Grimmory API key. Written by the Grimmory settings screen, never returned.",
		State:       SettingStateActive,
	},
	{
		Key: SettingGrimmoryUsername, Type: SettingTypeString, Default: "",
		Description: "Grimmory username, for servers that authenticate with a username and password instead of an API key.",
		State:       SettingStateActive,
	},
	{
		Key: SettingGrimmoryPassword, Type: SettingTypeString, Default: "",
		Description: "Grimmory password. Written by the Grimmory settings screen, never returned.",
		State:       SettingStateActive,
	},

	// Media servers (Jellyfin, Emby, Plex).
	{
		Key: SettingMediaServers, Type: SettingTypeString, Default: "",
		Description: "Media servers refreshed after an import, as JSON with their tokens. Written by the Media Servers settings screen, never returned.",
		State:       SettingStateInternal,
	},

	// Google Books.
	{
		Key: SettingGoogleBooksAPIKey, Type: SettingTypeString, Default: "",
		Description: "Google Books API key, used to enrich metadata. Saving a key adds the Google Books enricher straight away, without a restart; with no key Google Books is not asked at all.",
		State:       SettingStateActive,
	},
	{
		Key: LegacySettingGoogleBooksAPIKey, Type: SettingTypeString, Default: "",
		Description: "Original spelling of googlebooks.apiKey, still read as a fallback for installs that stored the key under it.",
		State:       SettingStateActive,
	},

	// Auth. Every key here is classified secret, so the generic settings API
	// refuses to write it and never returns it. They are listed anyway so the
	// registry is a complete account of the settings table rather than a
	// partial one.
	{
		Key: SettingAuthMode, Type: SettingTypeEnum, Default: "enabled",
		Values:      []string{"enabled", "local-only", "proxy", "disabled"},
		Description: "How requests are authenticated. Set through the security settings screen, not the generic settings API.",
		State:       SettingStateActive,
	},
	{
		Key: SettingAuthAPIKey, Type: SettingTypeString, Default: "",
		Description: "API key for machine to machine callers. Generated and rotated through the security settings screen.",
		State:       SettingStateActive,
	},
	{
		Key: SettingAuthSessionSecret, Type: SettingTypeString, Default: "",
		Description: "HMAC secret that signs session cookies. Generated on first boot.",
		State:       SettingStateActive,
	},
	{
		Key: SettingAuthSessionSecretPrevious, Type: SettingTypeString, Default: "",
		Description: "Previous session secret, consulted only to verify cookies signed before the last rotation.",
		State:       SettingStateInternal,
	},
	{
		Key: SettingOIDCProviders, Type: SettingTypeString, Default: "",
		Description: "JSON array of configured OIDC providers, client secrets included. Set through the OIDC endpoints.",
		State:       SettingStateActive,
	},
	{
		Key: SettingOIDCFirstAdminPromoted, Type: SettingTypeBool, Default: "false",
		Description: "One shot guard recording that an OIDC user has already been auto promoted to admin, so deleting every admin cannot trigger promotion again.",
		State:       SettingStateInternal,
	},
	{
		Key: SettingProxyFirstAdminPromoted, Type: SettingTypeBool, Default: "false",
		Description: "One shot guard recording that the first proxy provisioned account has already been promoted to admin, so deleting every admin cannot trigger promotion again.",
		State:       SettingStateInternal,
	},

	// Job state Bindery writes for itself.
	{
		Key: SettingLibraryLastScan, Type: SettingTypeString, Default: "",
		Description: "JSON summary of the most recent library scan, including every scanned path and every unmatched file.",
		State:       SettingStateInternal,
	},
	{
		Key: SettingAuthorBulkRefresh, Type: SettingTypeString, Default: "",
		Description: "JSON progress record for the refresh all authors job, served verbatim by its status endpoint.",
		State:       SettingStateInternal,
	},
	{
		Key: "telemetry.install_id", Type: SettingTypeString, Default: "",
		Description: "Random identifier generated on the first ping so repeat pings from one install are not counted as new ones.",
		State:       SettingStateInternal,
	},
}

// settingDescriptorsByKey indexes settingDescriptors for lookup. Built once at
// package init so validateSettingValue stays cheap on the request path.
var settingDescriptorsByKey = func() map[string]SettingDescriptor {
	m := make(map[string]SettingDescriptor, len(settingDescriptors))
	for _, d := range settingDescriptors {
		m[d.Key] = d
	}
	return m
}()

// validateImportTagSetting checks only import.tag. Empty disables tagging.
func validateImportTagSetting(key, value string) error {
	invalidTag := key == importer.SettingImportTag && value != "" && !importer.ValidImportTag(value)
	if invalidTag {
		return fmt.Errorf("enter one tag without commas or control characters")
	}
	return nil
}

// LookupSettingDescriptor returns the descriptor for key, with the secrecy and
// writability flags filled in.
func LookupSettingDescriptor(key string) (SettingDescriptor, bool) {
	d, ok := settingDescriptorsByKey[key]
	if !ok {
		return SettingDescriptor{}, false
	}
	return withSettingGates(d), true
}

// IsKnownSettingKey reports whether key has a descriptor. This is the check
// that turns an unrecognised key into a 400 instead of a row that is stored
// forever and read by nothing.
func IsKnownSettingKey(key string) bool {
	_, ok := settingDescriptorsByKey[key]
	return ok
}

// SettingDescriptors returns every descriptor, sorted by key, with the secrecy
// and writability flags filled in.
func SettingDescriptors() []SettingDescriptor {
	out := make([]SettingDescriptor, 0, len(settingDescriptors))
	for _, d := range settingDescriptors {
		out = append(out, withSettingGates(d))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// withSettingGates fills Secret, AdminOnly and Writable from the same
// classifiers the handler enforces, so a descriptor cannot advertise a gate
// that is not real.
func withSettingGates(d SettingDescriptor) SettingDescriptor {
	d.Secret = isSecretSetting(d.Key)
	d.AdminOnly = isAdminOnlySetting(d.Key)
	d.Writable = !d.Secret || isWritableSecretSetting(d.Key)
	return d
}
