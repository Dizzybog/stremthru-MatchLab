-- +goose NO TRANSACTION
-- CONCURRENTLY keeps imdb_torrent and torrent_info writable while these large
-- tables are indexed. An interrupted CONCURRENTLY build leaves an invalid
-- index that IF NOT EXISTS would skip, so such leftovers are dropped first.

-- +goose Up
-- +goose StatementBegin
DO $$
DECLARE
  leftover regclass;
BEGIN
  FOR leftover IN
    SELECT i.indexrelid::regclass FROM pg_index i
    JOIN pg_class c ON c.oid = i.indexrelid
    WHERE NOT i.indisvalid AND c.relname IN ('imdb_torrent_idx_hash', 'torrent_info_idx_unparsed')
  LOOP
    EXECUTE format('DROP INDEX %s', leftover);
  END LOOP;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS "imdb_torrent_idx_hash" ON "imdb_torrent" ("hash");

CREATE INDEX CONCURRENTLY IF NOT EXISTS "torrent_info_idx_unparsed" ON "torrent_info" ("created_at") WHERE "t_title" != "parser_input";

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS "torrent_info_idx_unparsed";

DROP INDEX CONCURRENTLY IF EXISTS "imdb_torrent_idx_hash";
