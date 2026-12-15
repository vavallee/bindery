package api

import (
	"database/sql"

	"github.com/vavallee/bindery/internal/db"
)

// queueReads are the repos the queue's polled read endpoints use: List,
// ListArrCompatible and FailedCount. Nothing else in QueueHandler reads
// through them, and nothing on them can write.
type queueReads struct {
	downloads *db.DownloadRepo
	clients   *db.DownloadClientRepo
	books     *db.BookRepo
}

// WithReadPool serves the queue's polled reads from pool, a read only pool
// from db.OpenReadPool, so a queue poll does not wait for a write transaction
// or a slow query holding the writer's one connection (#2147). A nil pool
// leaves every read on the writer, which is what tests on db.OpenMemory get.
//
// Only reads that end the request go here. The grab, retry and delete paths
// read and then write, and those reads stay on the writer so they see the
// state the write is serialised against.
func (h *QueueHandler) WithReadPool(pool *sql.DB) *QueueHandler {
	if pool == nil {
		h.reads = nil
		return h
	}
	h.reads = &queueReads{
		downloads: db.NewDownloadRepo(pool),
		clients:   db.NewDownloadClientRepo(pool),
		books:     db.NewBookRepo(pool),
	}
	return h
}

// listReads returns the repos for the polled read endpoints.
func (h *QueueHandler) listReads() *queueReads {
	if h.reads != nil {
		return h.reads
	}
	return &queueReads{downloads: h.downloads, clients: h.clients, books: h.books}
}
