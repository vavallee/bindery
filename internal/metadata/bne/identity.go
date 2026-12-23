package bne

import (
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

// BNE's records carry no authority identifier for their names ($0 is absent
// or unrelated), so a person is identified by the name heading as catalogued
// ("García Márquez, Gabriel"). The foreign ID is "bne:author:" plus the
// heading in unpadded base64url, so it survives URLs and turns back into a
// name query.
//
// The dates are deliberately not part of the ID. Older records omit them or
// the year of death, so one person's heading is "1964-" in one record and
// "1964-2020" in another, and an ID built from them would differ from search to
// search: Add Book looks an author up by exact foreign ID, so the same person
// would become two rows. The limits of a name only ID: two people with the same
// heading are one author, and a differently spelled heading is another.
const maxHeadingBytes = 84 // keeps an author ID within the API's 128 characters

// person is one name heading, with the dates as a display aid only.
type person struct {
	name  string // catalogue form, "Surname, Forename"
	dates string // "1927-2014", "" when the record has none
}

// foreignID is "" when the name is too long to encode.
func (p person) foreignID() string {
	if p.name == "" || len(p.name) > maxHeadingBytes {
		return ""
	}
	return authorPrefix + base64.RawURLEncoding.EncodeToString([]byte(p.name))
}

func personFromForeignID(foreignID string) (person, error) {
	bad := errors.New("bne: not an author id: " + strconv.Quote(foreignID))
	enc, ok := strings.CutPrefix(strings.TrimSpace(foreignID), authorPrefix)
	if !ok || len(enc) > base64.RawURLEncoding.EncodedLen(maxHeadingBytes) {
		return person{}, bad
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil || !utf8.Valid(raw) || strings.TrimSpace(string(raw)) == "" {
		return person{}, bad
	}
	return person{name: string(raw)}, nil
}

// displayName turns "García Márquez, Gabriel" into "Gabriel García Márquez".
func (p person) displayName() string {
	surname, forename, ok := strings.Cut(p.name, ", ")
	if !ok {
		return p.name
	}
	return forename + " " + surname
}

func (p person) toAuthor() *models.Author {
	id := p.foreignID()
	if id == "" {
		return nil
	}
	return &models.Author{
		ForeignID:        id,
		Name:             p.displayName(),
		SortName:         p.name,
		Disambiguation:   p.dates,
		MetadataProvider: providerName,
	}
}

// nameKey folds case, accents and punctuation out of a name, so a search for
// "garcia marquez" finds "García Márquez, Gabriel".
func (p person) nameKey() string {
	return strings.Join(strings.FieldsFunc(textutil.FoldForSearch(p.name), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}), " ")
}
