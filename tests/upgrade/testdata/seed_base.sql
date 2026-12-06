-- Representative rows, written into a database created by an old release.
-- Only tables and columns that exist at oldestSupportedRelease may be used
-- here. Ids start at 101 so they never collide with a release's own defaults.

INSERT INTO users (id, username, password_hash, role) VALUES
  (101, 'admin', 'x-not-a-real-hash', 'admin'),
  (102, 'reader', 'x-not-a-real-hash', 'user');

INSERT INTO root_folders (id, path, free_space, owner_user_id) VALUES (101, '/books', 1024, 101);
INSERT INTO quality_profiles (id, name, upgrade_allowed, cutoff, items, owner_user_id) VALUES
  (101, 'Seed quality', 0, 'epub', '[{"quality":"epub","allowed":true}]', 101);
INSERT INTO metadata_profiles (id, name, min_pages, allowed_languages, owner_user_id) VALUES
  (101, 'Seed metadata', 10, 'eng,fre', 101);

INSERT INTO authors (id, foreign_id, name, sort_name, description, monitored, quality_profile_id, root_folder_id, metadata_profile_id, owner_user_id) VALUES
  (101, 'OL101A', 'Astrid Lindgren', 'Lindgren, Astrid', 'It''s a test; with a semicolon', 1, 101, 101, 101, 101),
  (102, 'OL102A', 'Émile Zola', 'Zola, Émile', '', 0, 101, 101, 101, 102);
INSERT INTO author_aliases (id, author_id, name, source_ol_id) VALUES (101, 102, 'E. Zola', 'OL999A');

INSERT INTO books (id, foreign_id, author_id, title, sort_title, release_date, genres, status, media_type, language, asin, file_path, excluded, owner_user_id) VALUES
  (101, 'OL101W', 101, 'Pippi Longstocking', 'Pippi Longstocking', '1945-11-26', '["Children"]', 'imported', 'ebook', 'eng', 'B000000001', '/books/pippi.epub', 0, 101),
  (102, 'OL102W', 102, 'Germinal', 'Germinal', NULL, '[]', 'wanted', 'both', 'fre', '', '', 0, 102),
  (103, 'OL103W', 102, 'Nana', 'Nana', NULL, '[]', 'wanted', 'audiobook', '', '', '', 1, 102);

INSERT INTO book_files (id, book_id, format, path, size_bytes) VALUES (101, 101, 'ebook', '/books/pippi.epub', 2048);

INSERT INTO editions (id, foreign_id, book_id, title, isbn_13, format, language, is_ebook) VALUES
  (101, 'OL101M', 101, 'Pippi Longstocking', '9780000000002', 'EPUB', 'eng', 1);

INSERT INTO series (id, foreign_id, title, monitored) VALUES (101, 'seed:series', 'Les Rougon-Macquart', 1);
INSERT INTO series_books (series_id, book_id, position_in_series, primary_series) VALUES
  (101, 102, '13', 1),
  (101, 103, '9', 0);


INSERT INTO prowlarr_instances (id, name, url, api_key, created_at, updated_at) VALUES
  (101, 'Prowlarr', 'http://prowlarr:9696', 'key', '2026-01-02 03:04:05', '2026-01-02 03:04:05');
INSERT INTO indexers (id, name, type, url, api_key, categories, priority, enabled, prowlarr_instance_id, prowlarr_indexer_id) VALUES
  (101, 'Seed indexer', 'torznab', 'http://indexer/api', 'key', '[7020]', 10, 1, 101, 7);
INSERT INTO download_clients (id, name, type, host, port, api_key, category, username, password) VALUES
  (101, 'Seed client', 'qbittorrent', 'qbit', 8081, '', 'books', 'u', 'p');

INSERT INTO downloads (id, guid, book_id, edition_id, indexer_id, download_client_id, title, nzb_url, size, status, protocol, imported_at, torrent_id, owner_user_id) VALUES
  (101, 'guid-imported', 101, 101, 101, 101, 'Pippi.epub', 'http://indexer/1', 2048, 'imported', 'torrent', '2026-02-01 10:00:00', 'abc123', 101),
  (102, 'guid-queued', 102, NULL, 101, 101, 'Germinal.epub', 'http://indexer/2', 4096, 'queued', 'torrent', NULL, NULL, 102);

INSERT INTO pending_releases (id, book_id, title, indexer_id, guid, protocol, size, quality, reason, release_json) VALUES
  (101, 102, 'Germinal.mobi', 101, 'guid-pending', 'usenet', 100, 'mobi', 'delay', '{}');
INSERT INTO history (id, book_id, event_type, source_title, data) VALUES
  (101, 101, 'bookImported', 'Pippi.epub', '{"path":"/books/pippi.epub"}');
INSERT INTO blocklist (id, book_id, guid, title, indexer_id, reason) VALUES
  (101, 102, 'guid-blocked', 'Germinal.pdf', 101, 'bad file');

INSERT INTO notifications (id, name, url, on_upgrade) VALUES (101, 'Seed webhook', 'http://hook', 1);
INSERT INTO delay_profiles (id, usenet_delay, torrent_delay) VALUES (101, 30, 60);
INSERT INTO import_lists (id, name, url, root_folder_id, quality_profile_id) VALUES (101, 'Seed list', 'http://list', 101, 101);
INSERT INTO import_list_exclusions (id, foreign_id, title) VALUES (101, 'OL104W', 'Excluded');

INSERT INTO recommendations (id, user_id, foreign_id, rec_type, title) VALUES (101, 101, 'OL105W', 'series', 'Seed pick');
INSERT INTO recommendation_dismissals (user_id, foreign_id) VALUES (101, 'OL106W');
INSERT INTO recommendation_author_exclusions (user_id, author_name) VALUES (101, 'Nobody');

INSERT INTO settings (key, value) VALUES ('seed.setting', 'kept');
