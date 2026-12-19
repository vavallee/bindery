package openlibrary

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strings"

	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/models"
)

// volumeEditionSample is how many editions of a record are read when looking
// for the volume number its work record lacks. It is one request whatever the
// size, so it is wider than editionSampleCap: the first few editions of a
// volume are often the ones entered without a subtitle.
const volumeEditionSample = 50

// volumeLookupCap bounds the edition lookups one title can cost when several
// of its records have no subtitle.
const volumeLookupCap = 5

// addVolumeSubtitles appends the subtitle to works that share a title and are
// told apart only by a number in it, such as the four "Super Powereds" novels
// (#4500). Any other subtitle is left off: duplicate records of one work often
// differ in theirs, and the catalogue sync has to keep merging those by title.
//
// A record of such a set whose number cannot be found (no subtitle on the work
// or on its sampled editions, or the editions request failed) keeps the plain
// title. The catalogue sync does not bind it to a numbered sibling
// (indexer.VolumeSets), so it becomes a book of its own under the plain title
// instead of merging the set again.
//
// subtitles is keyed by work ID.
func (c *Client) addVolumeSubtitles(ctx context.Context, books []models.Book, subtitles map[string]string) {
	byTitle := make(map[string][]int)
	var order []string
	for i := range books {
		key := indexer.CanonicalDedupKey(books[i].Title)
		if _, ok := byTitle[key]; !ok {
			order = append(order, key)
		}
		byTitle[key] = append(byTitle[key], i)
	}

	for _, key := range order {
		group := byTitle[key]
		volumes := make(map[int]string)
		var bare []int
		for _, i := range group {
			sub := subtitles[books[i].ForeignID]
			if sub == "" {
				bare = append(bare, i)
			} else if indexer.IsVolumeSubtitle(sub) {
				volumes[i] = sub
			}
		}
		// A record of a set can lack the subtitle that its editions carry.
		if len(volumes) > 0 {
			if len(bare) > volumeLookupCap {
				slog.Info("openlibrary: more records without a subtitle than are looked up; the rest keep the plain title",
					"title", books[bare[0]].Title, "records", len(bare), "lookedUp", volumeLookupCap)
				bare = bare[:volumeLookupCap]
			}
			for _, i := range bare {
				if sub := c.editionVolume(ctx, books[i].ForeignID, books[i].Title); sub != "" {
					volumes[i] = sub
				}
			}
		}

		distinct := make(map[string]struct{})
		for _, sub := range volumes {
			distinct[strings.ToLower(sub)] = struct{}{}
		}
		if len(distinct) < 2 {
			continue
		}
		for i, sub := range volumes {
			books[i].Title += ": " + sub
			books[i].SortTitle = books[i].Title
		}
	}
}

// editionVolume returns the first volume subtitle among a work's editions, or
// "" when none has one or the editions could not be read. A failed read is
// logged: the record then keeps the plain title for this sync.
func (c *Client) editionVolume(ctx context.Context, workID, title string) string {
	u := fmt.Sprintf("%s/works/%s/editions.json?limit=%d", baseURL, url.PathEscape(workID), volumeEditionSample)
	var resp editionsResponse
	if err := c.getJSON(ctx, u, &resp); err != nil {
		slog.Warn("openlibrary: could not read the editions of a record that may be a numbered volume; it keeps the plain title",
			"work", workID, "title", title, "error", err)
		return ""
	}
	for _, e := range resp.Entries {
		if sub := strings.TrimSpace(e.Subtitle); indexer.IsVolumeSubtitle(sub) {
			return sub
		}
	}
	return ""
}
