-- +migrate Up
-- book_files.size_bytes has been written as 0 since the table was created, so a
-- stored 0 cannot tell "never measured" from "measured, and the file is empty".
-- size_known says which: 1 once Bindery has stat'd the file and stored what it
-- found (an empty file is then a real 0), 0 for every existing row and for a
-- row whose file could not be read. The backfill (BookFileRepo.BackfillSizes)
-- fills the 0 rows in small batches and sets the flag, so it never re-checks a
-- genuinely empty file and never marks an unreadable one as done (#4216).
ALTER TABLE book_files ADD COLUMN size_known INTEGER NOT NULL DEFAULT 0;

-- Partial, so the backfill's "which rows are still unknown" is a walk of just
-- those rows, and the index empties as the backfill finishes.
CREATE INDEX IF NOT EXISTS idx_book_files_size_unknown
    ON book_files(size_known)
    WHERE size_known = 0;
