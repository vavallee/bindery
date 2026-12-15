-- +migrate Up

-- Removal requests: a requester asks for a book that is in the library to be
-- taken out of it, and an admin approves or declines, the same queue an add
-- request waits in.
--
-- A removal is a third kind, 'book_removal', not a flag on a 'book' row,
-- because of the unique key: the person most likely to ask for a book to go
-- is the one who asked for it to be added, and their approved 'book' request
-- for the same foreign id already holds (owner, 'book', foreign_id).
--
-- SQLite cannot change a CHECK constraint, so the table is rebuilt with the
-- kind check widened and nothing else changed: every column, default, check
-- and foreign key below is 089's, plus created_via and created_by_user_id
-- from 113 and language from 145. Nothing references requests. Every row is
-- copied with its id.
--
-- The copy applies the foreign keys' own rules to anything left dangling
-- while foreign keys were off (the orphans migration 076 and the #1972 gate
-- deal with), because the insert into the new table would otherwise fail on
-- it and stop Bindery from starting, as 119 found. A request whose owner is
-- gone is not copied, which is what ON DELETE CASCADE would have done. A
-- decided_by, result_book_id, result_author_id or created_by_user_id that
-- points at nothing becomes NULL, which is what ON DELETE SET NULL would
-- have done.
--
-- The AUTOINCREMENT high water mark is carried over as well, so an id that
-- belonged to a withdrawn request is still never handed out again.

CREATE TABLE requests_new (
    id                 INTEGER  PRIMARY KEY AUTOINCREMENT,
    owner_user_id      INTEGER  NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind               TEXT     NOT NULL CHECK (kind IN ('book', 'author', 'book_removal')),
    foreign_id         TEXT     NOT NULL,
    media_type         TEXT     NOT NULL DEFAULT '',
    title              TEXT     NOT NULL DEFAULT '',
    author_name        TEXT     NOT NULL DEFAULT '',
    payload_json       TEXT     NOT NULL DEFAULT '{}',
    status             TEXT     NOT NULL DEFAULT 'pending'
                                CHECK (status IN ('pending', 'approving', 'approved', 'declined')),
    decline_reason     TEXT     NOT NULL DEFAULT '',
    decided_by         INTEGER  REFERENCES users(id) ON DELETE SET NULL,
    result_book_id     INTEGER  REFERENCES books(id) ON DELETE SET NULL,
    result_author_id   INTEGER  REFERENCES authors(id) ON DELETE SET NULL,
    created_at         DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at         DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    decided_at         DATETIME,
    claimed_at         INTEGER,
    claim_token        TEXT,
    created_via        TEXT     NOT NULL DEFAULT ''
                                CHECK (created_via IN ('', 'api_key', 'admin')),
    created_by_user_id INTEGER  REFERENCES users(id) ON DELETE SET NULL,
    language           TEXT     NOT NULL DEFAULT '',
    UNIQUE (owner_user_id, kind, foreign_id)
);

INSERT INTO requests_new
    (id, owner_user_id, kind, foreign_id, media_type, title, author_name, payload_json,
     status, decline_reason, decided_by, result_book_id, result_author_id, created_at,
     updated_at, decided_at, claimed_at, claim_token, created_via, created_by_user_id, language)
SELECT id, owner_user_id, kind, foreign_id, media_type, title, author_name, payload_json,
       status, decline_reason,
       CASE WHEN decided_by IN (SELECT id FROM users) THEN decided_by END,
       CASE WHEN result_book_id IN (SELECT id FROM books) THEN result_book_id END,
       CASE WHEN result_author_id IN (SELECT id FROM authors) THEN result_author_id END,
       created_at, updated_at, decided_at, claimed_at, claim_token, created_via,
       CASE WHEN created_by_user_id IN (SELECT id FROM users) THEN created_by_user_id END,
       language
FROM requests
WHERE owner_user_id IN (SELECT id FROM users);

DELETE FROM sqlite_sequence WHERE name = 'requests_new';
INSERT INTO sqlite_sequence (name, seq)
SELECT 'requests_new', seq FROM sqlite_sequence WHERE name = 'requests';

DROP TABLE requests;
ALTER TABLE requests_new RENAME TO requests;

-- 089's index went with the old table.
CREATE INDEX idx_requests_status_created ON requests (status, created_at);

-- +migrate Down

-- Removal requests cannot be stored under the old check, so they are dropped.

CREATE TABLE requests_old (
    id                 INTEGER  PRIMARY KEY AUTOINCREMENT,
    owner_user_id      INTEGER  NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind               TEXT     NOT NULL CHECK (kind IN ('book', 'author')),
    foreign_id         TEXT     NOT NULL,
    media_type         TEXT     NOT NULL DEFAULT '',
    title              TEXT     NOT NULL DEFAULT '',
    author_name        TEXT     NOT NULL DEFAULT '',
    payload_json       TEXT     NOT NULL DEFAULT '{}',
    status             TEXT     NOT NULL DEFAULT 'pending'
                                CHECK (status IN ('pending', 'approving', 'approved', 'declined')),
    decline_reason     TEXT     NOT NULL DEFAULT '',
    decided_by         INTEGER  REFERENCES users(id) ON DELETE SET NULL,
    result_book_id     INTEGER  REFERENCES books(id) ON DELETE SET NULL,
    result_author_id   INTEGER  REFERENCES authors(id) ON DELETE SET NULL,
    created_at         DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at         DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    decided_at         DATETIME,
    claimed_at         INTEGER,
    claim_token        TEXT,
    created_via        TEXT     NOT NULL DEFAULT ''
                                CHECK (created_via IN ('', 'api_key', 'admin')),
    created_by_user_id INTEGER  REFERENCES users(id) ON DELETE SET NULL,
    language           TEXT     NOT NULL DEFAULT '',
    UNIQUE (owner_user_id, kind, foreign_id)
);

INSERT INTO requests_old
    (id, owner_user_id, kind, foreign_id, media_type, title, author_name, payload_json,
     status, decline_reason, decided_by, result_book_id, result_author_id, created_at,
     updated_at, decided_at, claimed_at, claim_token, created_via, created_by_user_id, language)
SELECT id, owner_user_id, kind, foreign_id, media_type, title, author_name, payload_json,
       status, decline_reason, decided_by, result_book_id, result_author_id, created_at,
       updated_at, decided_at, claimed_at, claim_token, created_via, created_by_user_id, language
FROM requests WHERE kind IN ('book', 'author');

DROP TABLE requests;
ALTER TABLE requests_old RENAME TO requests;

CREATE INDEX idx_requests_status_created ON requests (status, created_at);
