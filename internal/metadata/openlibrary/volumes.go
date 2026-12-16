package openlibrary

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"

	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/models"
)

// volumeSubtitleRe matches a subtitle that only numbers the book: "Year 2",
// "Volume 3", "4".
var volumeSubtitleRe = regexp.MustCompile(`^(?:\p{L}+\.? )?\d{1,3}$`)

// addVolumeSubtitles appends the subtitle to works that share a title and are
// told apart only by a number in it, such as the four "Super Powereds" novels
// (#4500). Any other subtitle is left off: duplicate records of one work often
// differ in theirs, and the catalogue sync has to keep merging those by title.
//
// subtitles is keyed by work ID.
func (c *Client) addVolumeSubtitles(ctx context.Context, books []models.Book, subtitles map[string]string) {
	byTitle := make(map[string][]int)
	for i := range books {
		key := indexer.CanonicalDedupKey(books[i].Title)
		byTitle[key] = append(byTitle[key], i)
	}

	for _, group := range byTitle {
		volumes := make(map[int]string)
		var bare []int
		for _, i := range group {
			sub := subtitles[books[i].ForeignID]
			if sub == "" {
				bare = append(bare, i)
			} else if volumeSubtitleRe.MatchString(sub) {
				volumes[i] = sub
			}
		}
		// One record of a set can lack the subtitle that its editions carry.
		if len(volumes) > 0 && len(bare) == 1 {
			if sub := c.editionVolume(ctx, books[bare[0]].ForeignID); sub != "" {
				volumes[bare[0]] = sub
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
// "" when none has one.
func (c *Client) editionVolume(ctx context.Context, workID string) string {
	u := fmt.Sprintf("%s/works/%s/editions.json?limit=%d", baseURL, url.PathEscape(workID), editionSampleCap)
	var resp editionsResponse
	if err := c.getJSON(ctx, u, &resp); err != nil {
		slog.Debug("openlibrary: edition subtitle lookup failed", "work", workID, "error", err)
		return ""
	}
	for _, e := range resp.Entries {
		if sub := strings.TrimSpace(e.Subtitle); volumeSubtitleRe.MatchString(sub) {
			return sub
		}
	}
	return ""
}
