package main

import (
	"database/sql"
	"log/slog"

	"github.com/vavallee/bindery/internal/db"
)

// openReadPool opens the read only pool the polled endpoints read from
// (#2147). It must run after db.Open, which migrates the database; the pool
// refuses an unmigrated file anyway.
//
// A pool that will not open is not fatal. It returns nil, and every caller
// then reads through the writer, which is exactly how Bindery ran before the
// pool existed: slower under load, never wrong.
func openReadPool(path string) *sql.DB {
	pool, err := db.OpenReadPool(path)
	if err != nil {
		slog.Warn("read pool unavailable, serving every read from the writer connection", "error", err)
		return nil
	}
	return pool
}

func closeReadPool(pool *sql.DB) {
	if pool != nil {
		_ = pool.Close()
	}
}

// readOnlyUsers is a UserRepo on the read pool, or nil when there is none.
// Nothing that writes may be given it: every statement on it fails with
// SQLITE_READONLY.
func readOnlyUsers(pool *sql.DB) *db.UserRepo {
	if pool == nil {
		return nil
	}
	return db.NewUserRepo(pool)
}

// userReads returns the repo for the auth middleware's per request lookups:
// the read pool when there is one, else the writer. The proxy provisioner
// creates users, so it keeps p.users.
func (p *dbAuthProvider) userReads() *db.UserRepo {
	if p.readUsers != nil {
		return p.readUsers
	}
	return p.users
}
