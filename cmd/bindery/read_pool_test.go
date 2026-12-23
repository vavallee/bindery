package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
)

// The auth middleware runs these lookups on every request, so they are what
// would make a queue poll wait for the writer even with the queue's own reads
// on the pool (#2147). With the read pool attached they must answer while a
// write transaction holds the writer's one connection.
func TestAuthProviderUserLookupsUseTheReadPool(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.db")
	writer, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	pool := openReadPool(path)
	if pool == nil {
		t.Fatal("openReadPool returned nil for a migrated file")
	}
	t.Cleanup(func() { closeReadPool(pool) })

	ctx := context.Background()
	users := db.NewUserRepo(writer)
	admin, err := users.CreateFirstAdmin(ctx, "admin", "hash")
	if err != nil {
		t.Fatal(err)
	}
	p := &dbAuthProvider{settings: db.NewSettingsRepo(writer), users: users, readUsers: readOnlyUsers(pool)}

	tx, err := writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "UPDATE users SET session_epoch = session_epoch + 100"); err != nil {
		t.Fatal(err)
	}

	type result struct {
		setup bool
		op    int64
		role  string
		epoch int64
		err   error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		r.setup = p.SetupRequired()
		r.op = p.OperatorUserID(ctx)
		r.role = p.UserRole(ctx, admin.ID)
		r.epoch, r.err = p.UserSessionEpoch(ctx, admin.ID)
		done <- r
	}()
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.setup {
			t.Error("SetupRequired = true with an admin present")
		}
		if r.op != admin.ID {
			t.Errorf("OperatorUserID = %d, want %d", r.op, admin.ID)
		}
		if r.role != "admin" {
			t.Errorf("UserRole = %q, want admin", r.role)
		}
		if r.epoch >= 100 {
			t.Errorf("UserSessionEpoch = %d: the pool read the uncommitted transaction", r.epoch)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("auth user lookups waited for the writer's open transaction")
	}
}

func TestReadPoolFallsBackToTheWriter(t *testing.T) {
	if pool := openReadPool(":memory:"); pool != nil {
		closeReadPool(pool)
		t.Fatal("openReadPool opened an in-memory path")
	}
	closeReadPool(nil)
	users := db.NewUserRepo(nil)
	p := &dbAuthProvider{users: users, readUsers: readOnlyUsers(nil)}
	if p.userReads() != users {
		t.Fatal("with no read pool the auth lookups must use the writer's repo")
	}
}
