-- +migrate Up

-- Key author aliases on (owner, name) instead of name alone (#4691).
--
-- author_aliases.name was UNIQUE across the whole table, but with
-- BINDERY_ENFORCE_TENANCY on each account holds its own row for an author
-- (migration 130). When alice and bob both held 村上春樹, only the first to
-- refresh got the alias "Haruki Murakami": bob's copy could never save it, so
-- his library search for "Murakami" found nothing and every refresh retried
-- and failed.
--
-- The alias now carries the owner of the author row it points at, copied from
-- authors.owner_user_id, and the uniqueness moves to (owner, name). A NULL owner
-- (a shared author) counts as owner 0, as in authors (migration 130), because
-- SQLite treats NULLs as distinct in a UNIQUE index. The promise the old
-- constraint made, that one alias cannot point at two authors, is kept inside
-- one owner's rows; AuthorAliasRepo checks it in Go through the identity
-- alphabet, as before, and this index is the backstop for a byte-identical name.
--
-- Every existing name is unique on its own, so it is unique on the pair and the
-- index cannot fail to build on upgrade. SQLite cannot drop a column UNIQUE, so
-- the table is rebuilt; foreign keys are off for the rebuild (the runner takes
-- the bare PRAGMA lines out of the transaction). Rows are copied with their ids
-- and the AUTOINCREMENT counter is carried over.

PRAGMA foreign_keys = OFF;

CREATE TABLE author_aliases_new (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    author_id     INTEGER NOT NULL REFERENCES authors(id) ON DELETE CASCADE,
    name          TEXT    NOT NULL,
    source_ol_id  TEXT,
    created_at    DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    search_key    TEXT    NOT NULL DEFAULT '',
    owner_user_id INTEGER
);

INSERT INTO author_aliases_new (id, author_id, name, source_ol_id, created_at, search_key, owner_user_id)
SELECT al.id, al.author_id, al.name, al.source_ol_id, al.created_at, al.search_key, a.owner_user_id
FROM author_aliases al
LEFT JOIN authors a ON a.id = al.author_id;

INSERT INTO sqlite_sequence (name, seq)
SELECT 'author_aliases_new', 0
WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'author_aliases_new');

UPDATE sqlite_sequence
SET seq = MAX(seq, COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'author_aliases'), 0))
WHERE name = 'author_aliases_new';

DROP TABLE author_aliases;
ALTER TABLE author_aliases_new RENAME TO author_aliases;

CREATE INDEX idx_author_aliases_author_id    ON author_aliases(author_id);
CREATE INDEX idx_author_aliases_source_ol_id ON author_aliases(source_ol_id);
-- Lookups by name used the UNIQUE's automatic index.
CREATE INDEX idx_author_aliases_name         ON author_aliases(name);
CREATE UNIQUE INDEX idx_author_aliases_owner_name
    ON author_aliases(COALESCE(owner_user_id, 0), name);

PRAGMA foreign_keys = ON;

-- +migrate Down

-- Back to one alias per name across the instance. If two accounts hold the
-- same alias name the copy fails on the UNIQUE and the rollback stops, rather
-- than dropping one account's alias. Delete the duplicates first.

PRAGMA foreign_keys = OFF;

CREATE TABLE author_aliases_old (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    author_id     INTEGER NOT NULL REFERENCES authors(id) ON DELETE CASCADE,
    name          TEXT    NOT NULL UNIQUE,
    source_ol_id  TEXT,
    created_at    DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    search_key    TEXT    NOT NULL DEFAULT ''
);

INSERT INTO author_aliases_old (id, author_id, name, source_ol_id, created_at, search_key)
SELECT id, author_id, name, source_ol_id, created_at, search_key FROM author_aliases;

INSERT INTO sqlite_sequence (name, seq)
SELECT 'author_aliases_old', 0
WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'author_aliases_old');

UPDATE sqlite_sequence
SET seq = MAX(seq, COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'author_aliases'), 0))
WHERE name = 'author_aliases_old';

DROP TABLE author_aliases;
ALTER TABLE author_aliases_old RENAME TO author_aliases;

CREATE INDEX idx_author_aliases_author_id    ON author_aliases(author_id);
CREATE INDEX idx_author_aliases_source_ol_id ON author_aliases(source_ol_id);

PRAGMA foreign_keys = ON;
