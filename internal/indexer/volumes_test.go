package indexer

import "testing"

func TestIsVolumeSubtitle(t *testing.T) {
	for sub, want := range map[string]bool{
		"Year 2": true, "Volume 3": true, "volume 1": true, "Vol. 4": true, "4": true, " book 12 ": true,
		"Part 2": true, "Episode 3": true, "Season 1": true, "Issue 12": true, "Number 4": true, "No. 2": true, "VOL 9": true,
		"": false, "A Novel": false, "Unabridged": false, "Year Two": false,
		"1984": false, "The 2nd Year": false, "Book 1 of 3": false,
		// A word plus a number that does not number a volume.
		"Edition 7": false, "Version 2": false, "Grade 5": false, "Level 3": false,
		"Agent 47": false, "Chapter 1": false,
		// Volume words not on the list fall back to the old merge by title.
		"Teil 1": false, "Band 3": false, "Tome 2": false, "T. 2": false,
	} {
		if got := IsVolumeSubtitle(sub); got != want {
			t.Errorf("IsVolumeSubtitle(%q) = %v, want %v", sub, got, want)
		}
	}
}

func TestVolumeSets_Contains(t *testing.T) {
	sets := NewVolumeSets()
	for _, title := range []string{
		"Super Powereds: Year 2", "Super Powereds: Year 3 [Unabridged]",
		"Saga: Volume 1", "Saga: volume 1", // one volume twice is not a set
		"Dune: A Novel", "Dune: Unabridged",
		"Star Wars: A New Hope", "Star Wars: 2",
	} {
		sets.Add(title)
	}
	for title, want := range map[string]bool{
		"Super Powereds":         true,
		"super powereds: year 9": true,
		"Super Powereds: Year 2": true,
		"Saga":                   false,
		"Saga: Volume 1":         false,
		"Dune":                   false,
		"Star Wars":              false,
		"":                       false,
	} {
		if got := sets.Contains(title); got != want {
			t.Errorf("Contains(%q) = %v, want %v", title, got, want)
		}
	}
	var none *VolumeSets
	if none.Contains("Super Powereds") {
		t.Error("a nil VolumeSets contains a title")
	}
}

func TestTitleIndex_LookupWork(t *testing.T) {
	sets := NewVolumeSets()
	sets.Add("Super Powereds: Year 2")
	sets.Add("Super Powereds: Year 3")

	ix := NewTitleIndex[string]()
	ix.Add("Super Powereds: Year 2", "year2")
	ix.Add("Dune: A Novel", "dune")

	// Lookup alone accepts the one-sided subtitle; this is what merged the set.
	if _, ok := ix.Lookup("Super Powereds"); !ok {
		t.Fatal("precondition: Lookup no longer matches a plain title to a subtitled one")
	}
	if v, ok := ix.LookupWork("Super Powereds", sets); ok {
		t.Errorf("plain title matched %q inside a numbered set", v)
	}
	if v, ok := ix.LookupWork("super powereds: year 2", sets); !ok || v != "year2" {
		t.Errorf("exact match inside a set = %q, %v", v, ok)
	}
	if v, ok := ix.LookupWork("Dune", sets); !ok || v != "dune" {
		t.Errorf("one-sided subtitle outside a set = %q, %v, want a match", v, ok)
	}
	if v, ok := ix.LookupWork("Dune", nil); !ok || v != "dune" {
		t.Errorf("with no sets = %q, %v, want a match", v, ok)
	}

	// A subtitle that describes the book is still the plain title's own book
	// inside a set, in both directions.
	sets.Add("The Stand: Volume 1")
	sets.Add("The Stand: Volume 2")
	stand := NewTitleIndex[string]()
	stand.Add("The Stand: Volume 1", "v1")
	stand.Add("The Stand: The Complete and Uncut Edition", "uncut")
	if v, ok := stand.LookupWork("The Stand", sets); !ok || v != "uncut" {
		t.Errorf("plain title against a descriptive subtitle inside a set = %q, %v, want uncut", v, ok)
	}
	if v, ok := stand.LookupWork("The Stand: Volume 2", sets); ok {
		t.Errorf("a numbered title matched %q", v)
	}
	stand = NewTitleIndex[string]()
	stand.Add("The Stand", "plain")
	if v, ok := stand.LookupWork("The Stand: A Novel", sets); !ok || v != "plain" {
		t.Errorf("descriptive subtitle against the plain row inside a set = %q, %v, want plain", v, ok)
	}
	if v, ok := stand.LookupWork("The Stand: Volume 2", sets); ok {
		t.Errorf("a numbered title matched the plain row %q", v)
	}

	// The other direction: the plain title is stored, a numbered one comes in.
	plain := NewTitleIndex[string]()
	plain.Add("Super Powereds", "plain")
	if v, ok := plain.LookupWork("Super Powereds: Year 3", sets); ok {
		t.Errorf("numbered title matched the plain row %q", v)
	}
	if v, ok := plain.LookupWork("Super Powereds", sets); !ok || v != "plain" {
		t.Errorf("plain title against itself = %q, %v", v, ok)
	}
}

func TestVolumeSets_Separates(t *testing.T) {
	sets := NewVolumeSets()
	for _, title := range []string{"Super Powereds: Year 2", "Super Powereds: Year 3", "Saga: Volume 1"} {
		sets.Add(title)
	}
	for _, tt := range []struct {
		a, b string
		want bool
	}{
		{"Super Powereds", "Super Powereds: Year 2", true},
		{"Super Powereds: Year 2", "Super Powereds", true},
		{"Super Powereds", "Super Powereds: Year 9", true},
		{"Super Powereds", "Super Powereds: The Complete Edition", false},
		{"Super Powereds: A Novel", "Super Powereds", false},
		{"Super Powereds", "Super Powereds", false},
		{"Super Powereds: Year 2", "Super Powereds: Year 3", false}, // CompareTitles already says different
		{"Saga", "Saga: Volume 1", false},                           // one numbered title is not a set
		{"Dune", "Dune: A Novel", false},
	} {
		if got := sets.Separates(tt.a, tt.b); got != tt.want {
			t.Errorf("Separates(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
	var none *VolumeSets
	if none.Separates("Super Powereds", "Super Powereds: Year 2") {
		t.Error("a nil VolumeSets separates a pair")
	}
}
