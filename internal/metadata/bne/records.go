package bne

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/vavallee/bindery/internal/isbnutil"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

// mmsIDRe matches an Alma record number (controlfield 001). It is validated
// before it is put in a query and before it becomes a foreign ID.
var mmsIDRe = regexp.MustCompile(`^[0-9]{8,20}$`)

// maxGenres bounds the subject terms taken from one work.
const maxGenres = 10

// edition is what Bindery reads from one bibliographic record. BNE catalogues
// manifestations, so one record is one edition; works are assembled from them
// in works.go.
type edition struct {
	id            string // Alma record number
	title         string // 245 $a, with $n and $p for a part of a larger work
	subtitle      string // 245 $b
	originalTitle string // 240 $a of a translation
	language      string // normalised ISO 639-2/B
	publisher     string
	date          *time.Time
	entered       string // 008/00-05 date entered on file, as YYYYMMDD
	isbn13        []string
	isbn10        []string
	pages         int
	ebook         bool
	statement     string // 250 $a
	description   string // 520 $a
	genres        []string
	authors       []person
	narrators     []string // display names
}

// parseRecord turns a record into an edition. ok is false for anything that
// is not a book: the leader's type must be language material ("a"), its level
// not a serial, integrating resource or component part, and it needs a record
// number and a title. Every other field is optional.
func parseRecord(r marcRecord) (edition, bool) {
	if len(r.Leader) > 7 {
		if r.Leader[6] != 'a' && r.Leader[6] != ' ' {
			return edition{}, false
		}
		switch r.Leader[7] {
		case 's', 'i', 'a', 'b':
			return edition{}, false
		}
	}
	id := strings.TrimSpace(r.controlField("001"))
	if !mmsIDRe.MatchString(id) {
		return edition{}, false
	}
	title, subtitle := recordTitle(r)
	if title == "" {
		return edition{}, false
	}
	f008 := r.controlField("008")
	ed := edition{
		id:          id,
		title:       title,
		subtitle:    subtitle,
		language:    recordLanguage(r, f008),
		entered:     enteredDate(f008),
		statement:   r.first("250", "a"),
		description: strings.Join(strings.Fields(r.first("520", "a")), " "),
		genres:      recordGenres(r),
		ebook:       isElectronic(r),
		pages:       pageCount(r.first("300", "a")),
	}
	ed.originalTitle = originalTitle(r, title)
	ed.publisher, ed.date = publication(r)
	if ed.date == nil && len(f008) >= 11 {
		ed.date = parseYear(f008[7:11])
	}
	ed.isbn13, ed.isbn10 = recordISBNs(r)
	ed.authors, ed.narrators = recordCredits(r)
	return ed, true
}

// gmdRe is the material designation older records put in the title.
var gmdRe = regexp.MustCompile(`(?i)\s*\[(?:texto impreso|recurso electrónico)[^\]]*\]`)

// cleanTitle collapses whitespace, drops control characters (BNE marks
// non-sorting articles with some), the material designation and trailing ISBD
// punctuation, and unwraps a title the cataloguer supplied in brackets.
func cleanTitle(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = gmdRe.ReplaceAllString(s, "")
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimSpace(strings.TrimRight(s, " /:;,.="))
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") && strings.Count(s, "[") == 1 {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

// recordTitle reads 245. A volume catalogued under a larger work keeps its
// number ($n) and own title ($p), so volumes stay apart. The subtitle is $b
// without any parallel title, and is left out when $b is itself a parallel
// title (the text before it ends in "=").
func recordTitle(r marcRecord) (title, subtitle string) {
	fs := r.fields("245")
	if len(fs) == 0 {
		return "", ""
	}
	raw := fs[0].first("a")
	title = cleanTitle(raw)
	if title == "" {
		return "", ""
	}
	for _, sf := range fs[0].Subfields {
		if sf.Code == "n" || sf.Code == "p" {
			if part := cleanTitle(sf.Value); part != "" {
				title += ". " + part
			}
		}
	}
	parallel := strings.HasSuffix(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(gmdRe.ReplaceAllString(raw, "")), ":")), "=")
	if !parallel {
		b, _, _ := strings.Cut(fs[0].first("b"), " = ")
		subtitle = cleanTitle(b)
	}
	return title, subtitle
}

// collectiveTitles are uniform titles that name a kind of collection rather
// than one work; grouping on them would merge different books.
var collectiveTitles = map[string]bool{
	"obras": true, "obra": true, "works": true, "novelas": true, "novels": true,
	"cuentos": true, "relatos": true, "poesias": true, "poemas": true, "teatro": true,
	"antologia": true, "seleccion": true, "ensayos": true, "cartas": true,
}

// originalTitle is the uniform title (240 $a) of a translation: 240 $l names
// the language it was translated into, or 041 $h the one it came from. A
// uniform title for a selection or part ($k, $n, $p) is not a work's title.
func originalTitle(r marcRecord, title string) string {
	fs := r.fields("240")
	if len(fs) == 0 {
		return ""
	}
	f := fs[0]
	if f.first("l") == "" && r.first("041", "h") == "" {
		return ""
	}
	if f.first("k") != "" || f.first("n") != "" || f.first("p") != "" {
		return ""
	}
	t := cleanTitle(f.first("a"))
	if t == "" || collectiveTitles[textutil.FoldForSearch(t)] || titleKey(t) == titleKey(title) {
		return ""
	}
	return t
}

// recordLanguage is 041 $a, else 008/35-37. Codes that name no one language
// leave it empty.
func recordLanguage(r marcRecord, f008 string) string {
	code := r.first("041", "a")
	if code == "" && len(f008) >= 38 {
		code = f008[35:38]
	}
	code = strings.ToLower(strings.TrimSpace(code))
	switch {
	case len(code) != 3, code == "und", code == "mul", code == "zxx", strings.ContainsAny(code, "|^ "):
		return ""
	}
	return models.NormalizeLanguageCode(code)
}

func enteredDate(f008 string) string {
	if len(f008) < 6 || !allDigits(f008[:6]) {
		return ""
	}
	// Two digit years: MARC records do not predate the 1960s.
	if f008[:2] >= "60" {
		return "19" + f008[:6]
	}
	return "20" + f008[:6]
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// publication reads the publisher and year from 264 (second indicator "1",
// publication) or the older 260.
func publication(r marcRecord) (string, *time.Time) {
	var fields []dataField
	for _, df := range r.fields("264") {
		if strings.TrimSpace(df.Ind2) == "1" {
			fields = append(fields, df)
		}
	}
	for _, df := range append(fields, r.fields("260")...) {
		pub := strings.TrimSpace(strings.Trim(strings.Join(strings.Fields(df.first("b")), " "), " []:;,"))
		date := parseYear(df.first("c"))
		if pub != "" || date != nil {
			return pub, date
		}
	}
	return "", nil
}

// parseYear reads the first plausible four digit year in s: "c2001", "[2007]",
// "D.L. 2006".
func parseYear(s string) *time.Time {
	run := 0
	for i, r := range s {
		if r < '0' || r > '9' {
			run = 0
			continue
		}
		if run++; run == 4 {
			year, _ := strconv.Atoi(s[i-3 : i+1])
			if year < 1400 || year > 2100 {
				run = 0
				continue
			}
			t := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
			return &t
		}
	}
	return nil
}

// recordISBNs reads 020 $a. $z holds cancelled or invalid numbers and is not
// read.
func recordISBNs(r marcRecord) (isbn13, isbn10 []string) {
	for _, df := range r.fields("020") {
		for _, v := range df.all("a") {
			i13, i10 := isbnutil.Extract(v)
			if i13 != "" && !slices.Contains(isbn13, i13) {
				isbn13 = append(isbn13, i13)
			}
			if i10 != "" && !slices.Contains(isbn10, i10) {
				isbn10 = append(isbn10, i10)
			}
		}
	}
	return isbn13, isbn10
}

var pagesRe = regexp.MustCompile(`(\d+)\s*(?:páginas|pàgines|pages|p\.|p\b)`)

// pageCount reads "CXXXVIII, 609 p." or "164 páginas" from 300 $a. 0 when none
// is stated.
func pageCount(extent string) int {
	m := pagesRe.FindStringSubmatch(extent)
	if m == nil {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n <= 0 || n > 20000 {
		return 0
	}
	return n
}

// isElectronic reports an online or computer resource, from the carrier (338)
// or the extent (300).
func isElectronic(r marcRecord) bool {
	for _, v := range []string{r.first("338", "a"), r.first("300", "a")} {
		v = strings.ToLower(v)
		if strings.Contains(v, "recurso en línea") || strings.Contains(v, "recurso en linea") ||
			strings.Contains(v, "recurso electrónico") {
			return true
		}
	}
	return false
}

func recordGenres(r marcRecord) []string {
	var out []string
	seen := map[string]bool{}
	for _, tag := range []string{"655", "653"} {
		for _, df := range r.fields(tag) {
			for _, v := range df.all("a") {
				v = cleanTitle(v)
				if k := strings.ToLower(v); v != "" && !seen[k] && len(out) < maxGenres {
					seen[k] = true
					out = append(out, v)
				}
			}
		}
	}
	return out
}

// recordCredits reads the people in 100 and 700, in record order, as authors
// and narrators. Corporate bodies (110, 710) are not read, nor is a 700 that
// names a work (it has a $t).
//
// Relator codes ($4) decide the role when there are any, else the relator
// terms ($e). A field with neither is the author only when it is the main
// entry (100). A narrator goes to the narrator list and is never an author
// unless the record also credits them as one.
func recordCredits(r marcRecord) (authors []person, narrators []string) {
	for _, tag := range []string{"100", "700"} {
		for _, df := range r.fields(tag) {
			if df.first("t") != "" {
				continue
			}
			p := person{name: cleanName(df.first("a")), dates: cleanName(df.first("d"))}
			if p.name == "" {
				continue
			}
			author, narrator := roles(tag, df)
			if author {
				authors = append(authors, p)
			}
			if narrator {
				narrators = append(narrators, p.displayName())
			}
		}
	}
	return authors, models.CleanNarrators(narrators)
}

func cleanName(s string) string {
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, headingSep, " ")), " ")
	return strings.TrimSpace(strings.TrimRight(s, " ,;:."))
}

func roles(tag string, df dataField) (author, narrator bool) {
	codes, terms := df.all("4"), df.all("e")
	for _, term := range terms {
		switch t := strings.ToLower(strings.Trim(term, " .,")); t {
		case "narrador", "narradora":
			narrator = true
		case "autor", "autora": //nolint:misspell // Spanish relator term
			author = len(codes) == 0 || author
		}
	}
	for _, code := range codes {
		switch strings.ToLower(strings.TrimSpace(code)) {
		case "nrt":
			narrator = true
		case "aut":
			author = true
		}
	}
	if len(codes) == 0 && len(terms) == 0 {
		author = tag == "100"
	}
	return author, narrator
}
