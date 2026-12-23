package bne

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// maxTermRunes bounds a search term. A title longer than this is cut, which
// only makes a word search a little looser.
const maxTermRunes = 200

// bookFilter restricts a search to books. It keeps out sound recordings,
// printed music, maps and images.
const bookFilter = ` and alma.mms_material_type=BK`

// newestFirst orders results by publication year. Without it BNE returns them
// sorted by title, so the first page of a popular title is commentary on it
// that happens to start with "A".
const newestFirst = ` sortBy alma.main_pub_date/sort.descending`

// cqlTerm turns user text into one quoted CQL term, or "" when nothing
// searchable is left.
//
// The double quote and backslash are replaced with a space, not escaped:
// BNE's server does not honour \" (the query `alma.title="zz\" or
// alma.title=\"quijote"` matched 13886 records when tried), so escaping would
// let typed text change the query. The masking characters *, ? and ^,
// parentheses, comparison and slash characters and typographic double quotes
// go the same way. A keyword such as "or" or "sortBy" inside the quotes is
// just a word.
//
// The query indexes are constants and must stay so: BNE answers an unknown
// index with the whole catalogue, not with an error.
func cqlTerm(s string) string {
	s = norm.NFC.String(s)
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= maxTermRunes {
			break
		}
		if strings.ContainsRune(`"\*?^()<>=/“”„«»＂`, r) || unicode.IsControl(r) {
			r = ' '
		}
		b.WriteRune(r)
		n++
	}
	term := strings.Join(strings.Fields(b.String()), " ")
	if term == "" {
		return ""
	}
	return `"` + term + `"`
}
