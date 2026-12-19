-- +goose NO TRANSACTION
-- The daily torrent purge reads only rows changed since its last run, in
-- (timestamp, hash) order.
--
-- Merges the fork's earlier purge migrations, whose torrent_purge_check
-- table was created and later dropped, and keeps their version, the last of
-- them. A database that still has that table loses it here. CONCURRENTLY
-- keeps these large tables writable while they are indexed; an interrupted
-- build leaves an invalid index that IF NOT EXISTS would skip, so such
-- leftovers are dropped first.

-- +goose Up
DROP TABLE IF EXISTS "public"."torrent_purge_check";

-- +goose StatementBegin
DO $$
DECLARE
  leftover regclass;
BEGIN
  FOR leftover IN
    SELECT i.indexrelid::regclass FROM pg_index i
    JOIN pg_class c ON c.oid = i.indexrelid
    WHERE NOT i.indisvalid AND c.relname IN ('torrent_info_idx_updated_at', 'torrent_info_idx_parsed_at', 'torrent_stream_idx_uat', 'imdb_torrent_idx_uat')
  LOOP
    EXECUTE format('DROP INDEX %s', leftover);
  END LOOP;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS "torrent_info_idx_updated_at" ON "torrent_info" ("updated_at", "hash");

CREATE INDEX CONCURRENTLY IF NOT EXISTS "torrent_info_idx_parsed_at" ON "torrent_info" ("parsed_at", "hash");

CREATE INDEX CONCURRENTLY IF NOT EXISTS "torrent_stream_idx_uat" ON "torrent_stream" ("uat", "h");

CREATE INDEX CONCURRENTLY IF NOT EXISTS "imdb_torrent_idx_uat" ON "imdb_torrent" ("uat", "hash");

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS "imdb_torrent_idx_uat";

DROP INDEX CONCURRENTLY IF EXISTS "torrent_stream_idx_uat";

DROP INDEX CONCURRENTLY IF EXISTS "torrent_info_idx_parsed_at";

DROP INDEX CONCURRENTLY IF EXISTS "torrent_info_idx_updated_at";
