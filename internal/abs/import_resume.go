package abs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"slices"

	"github.com/vavallee/bindery/internal/db"
)

// A source without a checkpoint of its own (BookOrbit) used to start from the
// first item every time, so a library needing more provider lookups than one
// day's quota could fail to finish: each run spent quota again on the early
// items that stay unmatched (#4264). With item progress wired, every item that
// imports is recorded, and the next run passes over it while it is unchanged.
// A run that reaches the end forgets the records, so the run after it looks at
// every item again, including the ones still unmatched.

// itemProgressVersion is folded into the input hash. Bump it when the import
// rules change in a way that should revisit recorded items.
const itemProgressVersion = "1"

// WithItemProgress lets a run that was stopped part way continue where it left
// off. The Audiobookshelf importer does not set it: its enumerator keeps a
// checkpoint.
func (i *Importer) WithItemProgress(repo *db.ImportItemProgressRepo) *Importer {
	i.itemProgress = repo
	return i
}

// itemInputHash digests the item and the settings that decide what importing it
// does. It returns "" when it cannot, which records nothing.
func (i *Importer) itemInputHash(cfg ImportConfig, item NormalizedLibraryItem) string {
	// Their order carries no meaning and a source need not keep it.
	item.Genres = slices.Sorted(slices.Values(item.Genres))
	item.Narrators = slices.Sorted(slices.Values(item.Narrators))
	provider := ""
	if i.meta != nil {
		provider = i.meta.PrimaryProviderName()
	}
	data, err := json.Marshal([]any{itemProgressVersion, cfg.PathRemap, provider, item})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// itemAlreadyImported reports whether an earlier, unfinished run dealt with
// this item as it is now. The book it was linked to must still be there, so a
// deleted or rolled back book is imported again. Full runs and dry runs look
// at everything.
func (i *Importer) itemAlreadyImported(ctx context.Context, cfg ImportConfig, item NormalizedLibraryItem) bool {
	if i.itemProgress == nil || i.provenance == nil || cfg.Full || cfg.DryRun {
		return false
	}
	hash, err := i.itemProgress.InputHash(ctx, cfg.SourceID, cfg.LibraryID, item.ItemID)
	if err != nil {
		slog.Warn("import: read item progress failed", "itemID", item.ItemID, "error", err)
		return false
	}
	if hash == "" || hash != i.itemInputHash(cfg, item) {
		return false
	}
	link, err := i.provenance.GetByExternal(ctx, cfg.SourceID, item.LibraryID, entityTypeBook, item.ItemID)
	if err != nil || link == nil {
		return false
	}
	book, err := i.books.GetByID(ctx, link.LocalID)
	return err == nil && book != nil
}

func (i *Importer) recordItemImported(ctx context.Context, cfg ImportConfig, item NormalizedLibraryItem) {
	if i.itemProgress == nil || cfg.DryRun {
		return
	}
	hash := i.itemInputHash(cfg, item)
	if hash == "" {
		return
	}
	if err := i.itemProgress.Record(ctx, cfg.SourceID, cfg.LibraryID, item.ItemID, hash); err != nil {
		slog.Warn("import: record item progress failed", "itemID", item.ItemID, "error", err)
	}
}

func (i *Importer) clearItemProgress(ctx context.Context, cfg ImportConfig) {
	if i.itemProgress == nil || cfg.DryRun {
		return
	}
	for _, libraryID := range cfg.LibraryIDs {
		if err := i.itemProgress.Clear(ctx, cfg.SourceID, libraryID); err != nil {
			slog.Warn("import: clear item progress failed", "libraryID", libraryID, "error", err)
		}
	}
}
