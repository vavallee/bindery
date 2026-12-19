-- +migrate Up

-- Mark the author aliases a person chose in the Audiobookshelf review queue
-- (#4463). They used to be stored without a source, so the importer dropped
-- the ones whose names are nothing alike, such as a pen name. The review queue
-- keeps the choice: the name in the file and the author it was resolved to.
UPDATE author_aliases
SET source_ol_id = 'abs-review'
WHERE COALESCE(source_ol_id, '') = ''
  AND EXISTS (
    SELECT 1
    FROM abs_review_queue q
    WHERE TRIM(q.primary_author) = author_aliases.name
      AND q.resolved_author_foreign_id <> ''
      AND (
        q.resolved_author_foreign_id = (SELECT foreign_id FROM authors WHERE id = author_aliases.author_id)
        OR q.resolved_author_foreign_id IN (
          SELECT foreign_id FROM author_identifiers WHERE author_id = author_aliases.author_id
        )
      )
  );

-- +migrate Down

UPDATE author_aliases SET source_ol_id = NULL WHERE source_ol_id = 'abs-review';
