-- Rows for tables and columns newer than oldestSupportedRelease, written only
-- into releases from recentSeedFrom on. The base rows are already there.

UPDATE users SET session_epoch = 3, requests_auto_approve_override = 1 WHERE id = 102;
UPDATE authors SET monitor_mode = 'latest', monitor_latest_count = 4, locked_fields = '["description"]', description_source = 'seed' WHERE id = 101;
UPDATE books SET locked_fields = '["title"]', last_auto_search_at = '2026-03-04T05:06:07.000000000Z' WHERE id = 101;
UPDATE editions SET narrators = '["Reader One"]', locked_fields = '["title"]' WHERE id = 101;
UPDATE downloads SET media_type = 'ebook', import_path = '/dl/pippi', import_manual = 1 WHERE id = 101;
UPDATE indexers SET seed_ratio = 1.5, daily_query_limit = 50, freeleech_only = 1, download_client_id = 101 WHERE id = 101;
UPDATE download_clients SET path_remap = '/a:/b', remove_on_import = 1, proxy_username = 'p' WHERE id = 101;
UPDATE quality_profiles SET preferred_narrators = '["Reader One"]', remove_replaced = 1 WHERE id = 101;
UPDATE history SET owner_user_id = 101 WHERE id = 101;

UPDATE book_files SET size_known = 1 WHERE id = 101;
INSERT INTO requests (id, owner_user_id, kind, foreign_id, media_type, title, created_via) VALUES (101, 102, 'book', 'OL107W', 'ebook', 'Seed request', 'api_key');
INSERT INTO series_aliases (foreign_id, series_id) VALUES ('seed:merged-series', 101);
