package soulseek

import (
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/downloader/slskd"
)

// The source's deadline must fall after the client's own post wait work, or the
// partial results the client reads are thrown away by the caller's deadline.
func TestBudgetMarginCoversTheClientsPostWaitWork(t *testing.T) {
	if got := slskd.PostWaitMargin(); got != budgetMargin {
		t.Fatalf("slskd post wait margin %s != source budgetMargin %s", got, budgetMargin)
	}
	s := (&Source{name: "S"}).WithWait(40 * time.Second)
	if want := 40*time.Second + slskd.PostWaitMargin(); s.Budget() != want {
		t.Errorf("Budget() = %s, want %s", s.Budget(), want)
	}
}
