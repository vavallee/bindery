-- +migrate Up

-- The language a book request asks for (#4384), as the ISO 639-2/B code
-- Book.language stores. '' (every existing row, and the default) asks for no
-- particular language.
ALTER TABLE requests ADD COLUMN language TEXT NOT NULL DEFAULT '';

-- +migrate Down

ALTER TABLE requests DROP COLUMN language;
