package db

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// TestRequestRepo_AutoApproveAllowanceSurvivesReopenAndWithdraw: the daily
// allowance counts each automatic approval once, for good. Counting it off
// the request row let an account reopen an approved request (which clears the
// decision) or withdraw it once pending again (which deletes the row) and get
// the approval back, so adding and removing one book could go round all day.
func TestRequestRepo_AutoApproveAllowanceSurvivesReopenAndWithdraw(t *testing.T) {
	_, repo, users := newRequestsFixture(t)
	ctx := context.Background()
	owner := mustUser(t, users, "cycler")
	since := time.Now().UTC().Add(-time.Hour)
	const quota = 1

	first := mustRequest(t, repo, owner.ID, models.RequestKindBook, "OL-CYCLE-1")
	claimed, err := repo.ClaimAutoApprove(ctx, first.ID, owner.ID, since, quota)
	if err != nil {
		t.Fatalf("first automatic approval: %v", err)
	}
	if err := repo.Complete(ctx, first.ID, claimed.ClaimToken, nil, nil, ""); err != nil {
		t.Fatal(err)
	}
	second := mustRequest(t, repo, owner.ID, models.RequestKindBookRemoval, "OL-CYCLE-1")
	if _, err := repo.ClaimAutoApprove(ctx, second.ID, owner.ID, since, quota); !errors.Is(err, ErrRequestAutoApproveQuota) {
		t.Fatalf("second automatic approval of the day: err = %v, want the quota", err)
	}

	// Reopening the approved request must not hand the approval back.
	if err := repo.Reopen(ctx, first.ID, owner.ID, "", "", first.PayloadJSON, "", nil, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ClaimAutoApprove(ctx, second.ID, owner.ID, since, quota); !errors.Is(err, ErrRequestAutoApproveQuota) {
		t.Errorf("after reopening the approved request: err = %v, want the quota still spent", err)
	}
	if _, err := repo.ClaimAutoApprove(ctx, first.ID, owner.ID, since, quota); !errors.Is(err, ErrRequestAutoApproveQuota) {
		t.Errorf("the reopened request itself: err = %v, want the quota still spent", err)
	}
	// Nor must withdrawing it.
	if err := repo.DeletePendingForOwner(ctx, first.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ClaimAutoApprove(ctx, second.ID, owner.ID, since, quota); !errors.Is(err, ErrRequestAutoApproveQuota) {
		t.Errorf("after withdrawing the reopened request: err = %v, want the quota still spent", err)
	}

	// An admin's approval is not an automatic one and is never logged.
	other := mustUser(t, users, "queued")
	human := mustRequest(t, repo, other.ID, models.RequestKindBook, "OL-CYCLE-2")
	admin := mustUser(t, users, "boss")
	byAdmin, err := repo.Claim(ctx, human.ID, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Complete(ctx, human.ID, byAdmin.ClaimToken, nil, nil, ""); err != nil {
		t.Fatal(err)
	}
	next := mustRequest(t, repo, other.ID, models.RequestKindBook, "OL-CYCLE-3")
	if _, err := repo.ClaimAutoApprove(ctx, next.ID, other.ID, since, quota); err != nil {
		t.Errorf("automatic approval after an admin approved one: %v, want it allowed", err)
	}
}

// An admin approving through the API key, or an auth mode that gives no user
// id, is stored with decided_by NULL like an automatic approval. It is still
// an admin's approval and must not use up the requester's daily allowance,
// finished or still running.
func TestRequestRepo_AdminApprovalWithoutUserIDKeepsTheAllowance(t *testing.T) {
	_, repo, users := newRequestsFixture(t)
	ctx := context.Background()
	owner := mustUser(t, users, "allowance-owner")
	since := time.Now().UTC().Add(-time.Hour)
	const quota = 1

	byKey := mustRequest(t, repo, owner.ID, models.RequestKindBook, "OL-ALLOW-1")
	claimed, err := repo.Claim(ctx, byKey.ID, 0) // no user id: the API key
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Complete(ctx, byKey.ID, claimed.ClaimToken, nil, nil, ""); err != nil {
		t.Fatal(err)
	}
	running := mustRequest(t, repo, owner.ID, models.RequestKindBook, "OL-ALLOW-2")
	if _, err := repo.Claim(ctx, running.ID, 0); err != nil { // claimed, not finished
		t.Fatal(err)
	}

	auto := mustRequest(t, repo, owner.ID, models.RequestKindBook, "OL-ALLOW-3")
	claimed, err = repo.ClaimAutoApprove(ctx, auto.ID, owner.ID, since, quota)
	if err != nil {
		t.Fatalf("automatic approval after admin approvals with no user id: %v, want the allowance untouched", err)
	}
	if err := repo.Complete(ctx, auto.ID, claimed.ClaimToken, nil, nil, ""); err != nil {
		t.Fatal(err)
	}

	// The automatic one did use it.
	next := mustRequest(t, repo, owner.ID, models.RequestKindBook, "OL-ALLOW-4")
	if _, err := repo.ClaimAutoApprove(ctx, next.ID, owner.ID, since, quota); !errors.Is(err, ErrRequestAutoApproveQuota) {
		t.Errorf("second automatic approval: %v, want the quota error", err)
	}
}
