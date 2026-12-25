-- +migrate Up

-- Last successful Hardcover edition-list result. NULL means unknown:
-- never fetched, empty list, fetch not attempted, or cleared on rebind.
-- Existing rows stay NULL. Only the words available and none are stored.
--
-- The pre-migration checks rewind a fully migrated database and apply this
-- again. SQLite rejects ADD COLUMN IF NOT EXISTS, so a second add of this
-- same nullable column is skipped (addColumnAlreadyPresent).
ALTER TABLE books ADD COLUMN audiobook_edition TEXT;

-- +migrate Down

ALTER TABLE books DROP COLUMN audiobook_edition;
