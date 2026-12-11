package importer

import "testing"

func TestProposalScore(t *testing.T) {
	cases := []struct {
		name, title, author, candTitle, candAuthor string
		proposed, confident                        bool
	}{
		{"same title and author", "Citadel of Smoke", "Carrie Summers", "Citadel of Smoke", "Carrie Summers", true, true},
		{"inverted author", "The Martian", "Weir, Andy", "The Martian", "Andy Weir", true, true},
		{"another author", "Citadel of Smoke", "Carrie Summers", "Citadel of Smoke", "Gene Wolfe", false, false},
		{"another book", "Citadel of Smoke", "Carrie Summers", "The Citadel of the Autarch", "Carrie Summers", false, false},
		{"no author read", "Citadel of Smoke", "", "Citadel of Smoke", "Carrie Summers", true, false},
		{"no author and a loose title", "Citadel of Smoke", "", "Citadel of Smoke: A Novel", "Carrie Summers", false, false},
		{"subtitle added", "Mistborn", "Brandon Sanderson", "Mistborn: Secret History", "Brandon Sanderson", true, false},
		{"another volume", "Defiance of the Fall 7", "TheFirstDefier", "Defiance of the Fall 1", "TheFirstDefier", false, false},
		{"number added", "Defiance of the Fall", "TheFirstDefier", "Defiance of the Fall 2", "TheFirstDefier", false, false},
		{"no title", "", "Carrie Summers", "Citadel of Smoke", "Carrie Summers", false, false},
		{"no candidate author", "Citadel of Smoke", "Carrie Summers", "Citadel of Smoke", "", false, false},
	}
	for _, c := range cases {
		score, confident := ProposalScore(c.title, c.author, c.candTitle, c.candAuthor)
		if (score > 0) != c.proposed || confident != c.confident {
			t.Errorf("%s: score %v confident %v, want proposed %v confident %v", c.name, score, confident, c.proposed, c.confident)
		}
	}
}
