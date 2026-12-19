package indexer

import "testing"

// TestLookupWork_PairTable is the rule of #4500 as a table of pairs of works:
// does an incoming title resolve to a stored one, or stay a separate book?
//
// Each row is judged three ways that must agree: the stored and incoming
// titles alone, the same pair with unrelated works in the library, and, where
// the main title is already a numbered set, with two more volumes added. The
// answer for a pair does not depend on how many other works are around.
func TestLookupWork_PairTable(t *testing.T) {
	// siblings make "Super Powereds" and "Saga" numbered sets without
	// being the pair under test.
	cases := []struct {
		name     string
		stored   string
		incoming string
		siblings []string // other works of the same fetch, which define the set
		merge    bool
	}{
		{"two volumes of one set", "Super Powereds: Year 2", "Super Powereds: Year 3", nil, false},
		{"volume against volume, other words", "Saga: Volume 1", "Saga: Volume 2", nil, false},
		{"Book N against Book M", "The Wheel: Book 1", "The Wheel: Book 2", nil, false},
		{"bare number subtitles", "Odyssey: 1", "Odyssey: 2", nil, false},
		{"Part N against Part M", "Foundation: Part 1", "Foundation: Part 2", nil, false},
		{"plain stored, numbered incoming, set", "Super Powereds", "Super Powereds: Year 3", []string{"Super Powereds: Year 2"}, false},
		{"numbered stored, plain incoming, set", "Super Powereds: Year 2", "Super Powereds", []string{"Super Powereds: Year 3"}, false},
		{"plain stored, numbered incoming, set of three", "Saga", "Saga: Volume 2", []string{"Saga: Volume 1", "Saga: Volume 3"}, false},
		{"identical title", "Super Powereds: Year 2", "Super Powereds: Year 2", []string{"Super Powereds: Year 3"}, true},
		{"identical plain title", "Super Powereds", "Super Powereds", []string{"Super Powereds: Year 2", "Super Powereds: Year 3"}, true},
		{"same volume, case and spacing", "Super Powereds: Year 2", "super powereds: YEAR 2", []string{"Super Powereds: Year 3"}, true},
		{"empty subtitle on one side", "Dune:", "Dune", nil, true},
		{"empty subtitle in a set", "Saga:", "Saga", []string{"Saga: Volume 1", "Saga: Volume 2"}, true},
		{"descriptive subtitle on one side", "Dune", "Dune: A Novel", nil, true},
		{"descriptive subtitle stored", "Dune: A Novel", "Dune", nil, true},
		{"descriptive subtitle inside a set", "The Stand", "The Stand: The Complete and Uncut Edition", []string{"The Stand: Volume 1", "The Stand: Volume 2"}, true},
		{"descriptive stored inside a set", "The Stand: The Complete and Uncut Edition", "The Stand", []string{"The Stand: Volume 1", "The Stand: Volume 2"}, true},
		{"one numbered subtitle only is not a set", "Dune", "Dune: Book 1", nil, true},
		{"one numbered subtitle stored only", "Dune: Book 1", "Dune", nil, true},
		{"Book One against Book 1 is not a volume subtitle", "Hyperion: Book One", "Hyperion: Book 1", nil, false},
		{"Book One against plain", "Hyperion: Book One", "Hyperion", nil, true},
		{"year edition against plain", "Dune (2021 Edition)", "Dune", nil, true},
		{"year edition against another year", "Dune (2021 Edition)", "Dune: Year 2", []string{"Dune: Year 3"}, false},
		{"translated title is another work", "Super Powereds: Year 2", "Superhelden: Year 2", []string{"Super Powereds: Year 3"}, false},
		{"omnibus against a volume", "Super Powereds: Year 2", "Super Powereds: Omnibus", []string{"Super Powereds: Year 3"}, false},
		{"omnibus against the plain title", "Super Powereds", "Super Powereds: The Complete Omnibus", []string{"Super Powereds: Year 2", "Super Powereds: Year 3"}, true},
		{"numbered words not on the list", "Teil: Teil 1", "Teil: Teil 2", nil, false},
		{"edition numbers are not volumes", "Dune: Edition 7", "Dune", []string{"Dune: Edition 8"}, true},
	}
	noise := []string{"Moby Dick: Volume 1", "Moby Dick: Volume 2", "Emma", "Persuasion: A Novel", "Neuromancer"}

	lookup := func(stored, incoming string, others []string) bool {
		sets := NewVolumeSets()
		ix := NewTitleIndex[string]()
		for _, title := range append([]string{stored, incoming}, others...) {
			sets.Add(title)
		}
		ix.Add(stored, "stored")
		for _, o := range others {
			ix.Add(o, "other:"+o)
		}
		v, ok := ix.LookupWork(incoming, sets)
		return ok && v == "stored"
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := lookup(tc.stored, tc.incoming, tc.siblings); got != tc.merge {
				t.Errorf("%q against %q with siblings %v: merged = %v, want %v", tc.incoming, tc.stored, tc.siblings, got, tc.merge)
			}
			if got := lookup(tc.stored, tc.incoming, append(append([]string{}, tc.siblings...), noise...)); got != tc.merge {
				t.Errorf("with unrelated works in the library: merged = %v, want %v", got, tc.merge)
			}
			// Where the main title is already a numbered set, more volumes of it
			// change nothing.
			probe := NewVolumeSets()
			for _, title := range append([]string{tc.stored, tc.incoming}, tc.siblings...) {
				probe.Add(title)
			}
			if probe.Contains(tc.incoming) {
				main, _ := SplitSubtitle(tc.incoming)
				more := append(append([]string{}, tc.siblings...), main+": Volume 77", main+": Volume 78")
				if got := lookup(tc.stored, tc.incoming, more); got != tc.merge {
					t.Errorf("with two more volumes of the set: merged = %v, want %v", got, tc.merge)
				}
			}
		})
	}
}
