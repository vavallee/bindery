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
// or unrelated), so a person is identified by the catalogue heading itself:
// the name ("García Márquez, Gabriel") and, when there are any, the dates
// ("1927-2014"). The foreign ID is "bne:author:" plus that pair in unpadded
// base64url, so it survives URLs and can be turned back into a name query.
const (
	// maxHeadingBytes keeps an author ID within the 128 characters the API
	// accepts for a foreign ID. A longer heading loses its dates; a longer
	// name gets no ID.
	maxHeadingBytes = 84
	headingSep      = "\x1f"
)

// person is one name heading.
type person struct {
	name  string // catalogue form, "Surname, Forename"
	dates string // "1927-2014", "" when the record has none
}

// foreignID is "" when the name is too long to encode.
func (p person) foreignID() string {
	s := p.name + headingSep + p.dates
	if len(s) > maxHeadingBytes {
		s = p.name + headingSep
	}
	if p.name == "" || len(s) > maxHeadingBytes {
		return ""
	}
	return authorPrefix + base64.RawURLEncoding.EncodeToString([]byte(s))
}

func personFromForeignID(foreignID string) (person, error) {
	bad := errors.New("bne: not an author id: " + strconv.Quote(foreignID))
	enc, ok := strings.CutPrefix(strings.TrimSpace(foreignID), authorPrefix)
	if !ok || len(enc) > base64.RawURLEncoding.EncodedLen(maxHeadingBytes) {
		return person{}, bad
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil || !utf8.Valid(raw) {
		return person{}, bad
	}
	name, dates, ok := strings.Cut(string(raw), headingSep)
	if !ok || strings.TrimSpace(name) == "" {
		return person{}, bad
	}
	return person{name: name, dates: dates}, nil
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

// nameKey folds case, accents and punctuation out of a name, so "Garcia
// Marquez, Gabriel" and "García Márquez, Gabriel" are one.
func (p person) nameKey() string {
	return strings.Join(strings.FieldsFunc(textutil.FoldForSearch(p.name), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}), " ")
}

// birthYear is the first four digit run of the dates, "" when there is none.
func (p person) birthYear() string {
	run := 0
	for i, r := range p.dates {
		if r < '0' || r > '9' {
			run = 0
			continue
		}
		if run++; run == 4 {
			return p.dates[i-3 : i+1]
		}
	}
	return ""
}

// identities settles which headings in a result set are the same person:
// older records often omit the dates, or the year of death. Headings share a
// person when the name and birth year match; an undated heading joins the
// dated one when exactly one birth year goes with that name. The value kept is
// the heading with the longest dates.
type identities struct {
	byName map[string]map[string]person // name key, then birth year
}

func newIdentities(people []person) identities {
	ids := identities{byName: map[string]map[string]person{}}
	for _, p := range people {
		key, year := p.nameKey(), p.birthYear()
		years := ids.byName[key]
		if years == nil {
			years = map[string]person{}
			ids.byName[key] = years
		}
		if have, ok := years[year]; !ok || len(p.dates) > len(have.dates) {
			years[year] = p
		}
	}
	return ids
}

func (ids identities) resolve(p person) person {
	years := ids.byName[p.nameKey()]
	year := p.birthYear()
	if year == "" {
		var dated []person
		for y, candidate := range years {
			if y != "" {
				dated = append(dated, candidate)
			}
		}
		if len(dated) == 1 {
			return dated[0]
		}
	}
	if have, ok := years[year]; ok {
		return have
	}
	return p
}
