package bne

import (
	"slices"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// record builds a synthetic MARC record for the cases no recorded fixture
// has: "245" maps to subfields given as code and value pairs.
func record(fields ...dataField) marcRecord {
	return marcRecord{
		Leader:        "00000nam a2200000 c 4500",
		ControlFields: []controlField{{Tag: "001", Value: "991000000000000001"}},
		DataFields:    fields,
	}
}

func field(tag string, pairs ...string) dataField {
	df := dataField{Tag: tag}
	for i := 0; i+1 < len(pairs); i += 2 {
		df.Subfields = append(df.Subfields, subfield{Code: pairs[i], Value: pairs[i+1]})
	}
	return df
}

func TestNarratorIsNeverAnAuthor(t *testing.T) {
	r := record(
		field("100", "a", "Cervantes Saavedra, Miguel de", "d", "1547-1616", "4", "aut"),
		field("245", "a", "Rinconete y Cortadillo"),
		field("700", "a", "Porras, Concha", "e", "narrador", "4", "nrt"),
		field("700", "a", "Voz, Ana", "e", "narradora"),
		field("700", "a", "Morán, José", "e", "adaptador", "4", "adp"),
		field("700", "a", "Sin, Rol"),
		field("700", "a", "Otra, Autora", "e", "autor", "4", "aut"), //nolint:misspell // Spanish relator term
	)
	ed, ok := parseRecord(r)
	if !ok {
		t.Fatal("not parsed")
	}
	var authors []string
	for _, p := range ed.authors {
		authors = append(authors, p.displayName())
	}
	if want := []string{"Miguel de Cervantes Saavedra", "Autora Otra"}; !slices.Equal(authors, want) {
		t.Errorf("authors = %q, want %q", authors, want)
	}
	if want := []string{"Concha Porras", "Ana Voz"}; !slices.Equal(ed.narrators, want) {
		t.Errorf("narrators = %q, want %q", ed.narrators, want)
	}
	b := groupWorks([]edition{ed})[0]
	if b.Narrator != "Concha Porras, Ana Voz" || len(b.Editions[0].Narrators) != 2 || len(b.CreditedAuthorForeignIDs) != 2 {
		t.Errorf("book narrator = %q, edition = %q, credited = %d", b.Narrator, b.Editions[0].Narrators, len(b.CreditedAuthorForeignIDs))
	}
}

func TestOnlyBooksAreRead(t *testing.T) {
	for leader, want := range map[string]bool{
		"00000nam a2200000": true, "00000nac a2200000": true,
		"00000ncm a2200000": false, "00000nim a2200000": false, "00000ntm a2200000": false,
		"00000nas a2200000": false, "00000naa a2200000": false,
	} {
		r := record(field("245", "a", "T"))
		r.Leader = leader
		if _, ok := parseRecord(r); ok != want {
			t.Errorf("leader %q parsed = %v, want %v", leader, ok, want)
		}
	}
}

func TestTitles(t *testing.T) {
	for _, tc := range []struct {
		fields       dataField
		title, under string
	}{
		{field("245", "a", "La mala hora", "h", "[Texto impreso] :", "b", "novela"), "La mala hora", "novela"},
		{field("245", "a", "El accidente del camello real =", "b", "The royal camel accident"), "El accidente del camello real", ""},
		{field("245", "a", "Obras completas.", "n", "2,", "p", "Novelas"), "Obras completas. 2. Novelas", ""},
		{field("245", "a", "[Cuentos]"), "Cuentos", ""},
		{field("245", "a", "Memorias :", "b", "de una cómica = Memòries"), "Memorias", "de una cómica"},
	} {
		title, subtitle := recordTitle(record(tc.fields))
		if title != tc.title || subtitle != tc.under {
			t.Errorf("title = %q / %q, want %q / %q", title, subtitle, tc.title, tc.under)
		}
	}
}

func TestOriginalTitleOnlyOfATranslation(t *testing.T) {
	for name, tc := range map[string]struct {
		uniform dataField
		want    string
	}{
		"translation": {field("240", "a", "Cien años de soledad", "l", "Francés"), "Cien años de soledad"},
		"no language": {field("240", "a", "Cien años de soledad"), ""},
		"collective":  {field("240", "a", "Poesías", "l", "Inglés"), ""},
		"selection":   {field("240", "a", "Cuentos de la selva", "k", "Selección", "l", "Inglés"), ""},
	} {
		if got := originalTitle(record(tc.uniform), "Cent ans de solitude"); got != tc.want {
			t.Errorf("%s: original title = %q, want %q", name, got, tc.want)
		}
	}
}

// The ID is the name alone, so a namesake's records are kept with the author
// and an author's own undated records are too.
func TestEditionsByNameOnly(t *testing.T) {
	eds := []edition{
		{id: "1", title: "A", authors: []person{{name: "Martín, Juan", dates: "1900-1960"}}},
		{id: "2", title: "B", authors: []person{{name: "Martin, Juan", dates: "1970-"}}},
		{id: "3", title: "C", authors: []person{{name: "Otro, Pedro"}, {name: "Martín, Juan"}}},
		{id: "4", title: "D", authors: []person{{name: "Otro, Pedro"}}},
	}
	who := person{name: "Martín, Juan"}
	var ids []string
	for _, ed := range editionsBy(eds, who) {
		ids = append(ids, ed.id)
		if ed.authors[0] != who {
			t.Errorf("edition %s is filed under %+v", ed.id, ed.authors[0])
		}
	}
	if got := strings.Join(ids, ","); got != "1,2,3" {
		t.Errorf("kept %s, want 1,2,3", got)
	}
}

func TestRankBooks(t *testing.T) {
	author := &models.Author{Name: "Gabriel García Márquez"}
	books := []models.Book{
		{Title: "Cien años de soledad, Gabriel García Márquez"},
		{Title: "Mito y razón en Cien años de soledad", Author: author},
		{Title: "Cien años de soledad", Author: author},
	}
	rankBooks(books, "cien años de soledad garcía márquez")
	if books[0].Title != "Cien años de soledad" || books[2].Author != nil {
		t.Errorf("order = %q, %q, %q", books[0].Title, books[1].Title, books[2].Title)
	}
}
