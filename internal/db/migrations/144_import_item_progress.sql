-- +migrate Up
-- Remembers which items of a library import have been dealt with since the
-- last run that reached the end, so a run stopped part way (a provider's daily
-- quota) does not start again from the first item (#4264). input_hash digests
-- the item as the source described it, so a changed item is imported again.
-- Rows are removed when a run completes.
-- NOTE: the migration runner splits on semicolons, so keep them out of comments.
CREATE TABLE IF NOT EXISTS import_item_progress (
    source_id  TEXT NOT NULL,
    library_id TEXT NOT NULL,
    item_id    TEXT NOT NULL,
    input_hash TEXT NOT NULL,
    PRIMARY KEY (source_id, library_id, item_id)
);

-- +migrate Down
-- Additive and only read by the BookOrbit import, so leaving it in place is harmless.
