-- +goose NO TRANSACTION
-- MatchLab mapping state on torrent_info, and the indexes of the mapping and
-- parsing queues.
--
-- Merges the fork's earlier matchlab mapping state, retry count, pending
-- queue index and unparsed/unmapped index migrations, and keeps their
-- version, the last of them. A database that ran only some of them runs this
-- one; every step is safe to repeat.
--
-- * Queue index predicates use IS NULL tests only: Postgres must prove a
--   partial index's predicate from the query, and with
--   t_title = parser_input in it some databases never used the index.
-- * CONCURRENTLY keeps the large tables writable while they are indexed.

-- +goose Up
ALTER TABLE "torrent_info" ADD COLUMN IF NOT EXISTS "matchlab_mapped_at" timestamptz;
ALTER TABLE "torrent_info" ADD COLUMN IF NOT EXISTS "matchlab_file_revision" bigint NOT NULL DEFAULT 0;
ALTER TABLE "torrent_info" ADD COLUMN IF NOT EXISTS "matchlab_retry_at" timestamptz;
ALTER TABLE "torrent_info" ADD COLUMN IF NOT EXISTS "matchlab_parse_retry_at" timestamptz;
-- Counts MatchLab no-matches in a row, so their retries back off.
ALTER TABLE "torrent_info" ADD COLUMN IF NOT EXISTS "matchlab_retry_count" integer NOT NULL DEFAULT 0;

-- An interrupted CREATE INDEX CONCURRENTLY leaves an invalid index that
-- IF NOT EXISTS would skip, so such leftovers are dropped first.
-- +goose StatementBegin
DO $$
DECLARE
  leftover regclass;
BEGIN
  FOR leftover IN
    SELECT i.indexrelid::regclass FROM pg_index i
    JOIN pg_class c ON c.oid = i.indexrelid
    WHERE NOT i.indisvalid
      AND (c.relname LIKE 'idx\_torrent\_info\_matchlab\_%' OR c.relname IN ('imdb_torrent_idx_hash', 'torrent_info_idx_unparsed'))
  LOOP
    EXECUTE format('DROP INDEX IF EXISTS %s', leftover);
  END LOOP;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS "idx_torrent_info_matchlab_pending_unmapped" ON "torrent_info" ("parser_version", "hash")
  WHERE "matchlab_mapped_at" IS NULL AND "matchlab_retry_at" IS NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS "idx_torrent_info_matchlab_pending_retry" ON "torrent_info" ("parser_version", "matchlab_retry_at")
  WHERE "matchlab_mapped_at" IS NULL AND "matchlab_retry_at" IS NOT NULL;

CREATE INDEX CONCURRENTLY IF NOT EXISTS "imdb_torrent_idx_hash" ON "imdb_torrent" ("hash");

CREATE INDEX CONCURRENTLY IF NOT EXISTS "torrent_info_idx_unparsed" ON "torrent_info" ("created_at") WHERE "t_title" != "parser_input";

-- Queue indexes of earlier versions, where a database still has them.
DROP INDEX CONCURRENTLY IF EXISTS "idx_torrent_info_matchlab_pending_fresh";
DROP INDEX CONCURRENTLY IF EXISTS "idx_torrent_info_matchlab_pending";
DROP INDEX CONCURRENTLY IF EXISTS "idx_torrent_info_matchlab_parser_version";

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS "torrent_info_idx_unparsed";
DROP INDEX CONCURRENTLY IF EXISTS "imdb_torrent_idx_hash";
DROP INDEX CONCURRENTLY IF EXISTS "idx_torrent_info_matchlab_pending_retry";
DROP INDEX CONCURRENTLY IF EXISTS "idx_torrent_info_matchlab_pending_unmapped";

ALTER TABLE "torrent_info" DROP COLUMN IF EXISTS "matchlab_retry_count";
ALTER TABLE "torrent_info" DROP COLUMN IF EXISTS "matchlab_parse_retry_at";
ALTER TABLE "torrent_info" DROP COLUMN IF EXISTS "matchlab_retry_at";
ALTER TABLE "torrent_info" DROP COLUMN IF EXISTS "matchlab_file_revision";
ALTER TABLE "torrent_info" DROP COLUMN IF EXISTS "matchlab_mapped_at";
