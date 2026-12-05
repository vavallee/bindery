-- +migrate Up

-- The earliest moment the external import tool could have had a download's
-- files (#4257): just before they were placed in the drop folder, or, with no
-- drop folder, when the download completed. A library scan retires a handed off
-- row only for a file that changed after this, so a file that was already on
-- disk never counts as the hand off arriving.
--
-- Deliberately no backfill. A row handed off before this migration has no
-- trustworthy stamp (completed_at can be days older than a pair gated release),
-- so it stays in the queue until it is removed, as before.
ALTER TABLE downloads ADD COLUMN handed_off_at DATETIME;

-- +migrate Down

ALTER TABLE downloads DROP COLUMN handed_off_at;
