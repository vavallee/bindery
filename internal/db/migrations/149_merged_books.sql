-- +migrate Up
-- Tombstones for books merged by hand into another book (#1358).
--
-- A manual merge folds a loser book into a winner and deletes the loser row.
-- Without a record of the loser's upstream ids the next author refresh, add
-- book, series fill or import would mint the loser again from the same
-- provider id. One row is written per identity the loser carried (its primary
-- foreign_id and every book_identifiers row), so each later writer can ask
-- "was this id merged away" with one indexed probe.
--
-- owner_user_id mirrors books.owner_user_id: NULL is the unowned (shared)
-- scope, and a merge never crosses owners, so a tombstone only blocks a
-- creation in the scope that merged it.
--
-- winner_book_id cascades: deleting the winner forgets the merge, so the loser
-- may be fetched again. A second merge of the winner into another book
-- repoints these rows instead (see BookRepo.Merge).
--
-- loser_title is kept for the later alternate titles work and for audit.
CREATE TABLE IF NOT EXISTS merged_books (
    id                 INTEGER  PRIMARY KEY AUTOINCREMENT,
    loser_foreign_id   TEXT     NOT NULL,
    loser_book_id      INTEGER  NOT NULL,
    loser_title        TEXT     NOT NULL DEFAULT '',
    winner_book_id     INTEGER  NOT NULL REFERENCES books(id) ON DELETE CASCADE,
    owner_user_id      INTEGER,
    merged_by_user_id  INTEGER,
    merged_at          DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_merged_books_owner_foreign
    ON merged_books (COALESCE(owner_user_id, 0), loser_foreign_id);
CREATE INDEX IF NOT EXISTS idx_merged_books_winner ON merged_books (winner_book_id);

-- +migrate Down
DROP TABLE IF EXISTS merged_books;
