-- +migrate Up

-- Last successful Hardcover edition-list result. NULL means unknown:
-- never fetched, empty list, fetch not attempted, or cleared on rebind.
-- Existing rows stay NULL. Only the words available and none are stored.
ALTER TABLE books ADD COLUMN audiobook_edition TEXT;

-- +migrate Down

ALTER TABLE books DROP COLUMN audiobook_edition;
