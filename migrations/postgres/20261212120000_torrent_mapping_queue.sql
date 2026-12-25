-- MatchLab mapping state on torrent_info, and the indexes of the mapping and
-- parsing queues.
--
-- Queue index predicates use IS NULL tests only: Postgres must prove a
-- partial index's predicate from the query, and with t_title = parser_input
-- in it some databases never used the index.

-- +goose Up
ALTER TABLE "torrent_info" ADD COLUMN IF NOT EXISTS "matchlab_mapped_at" timestamptz;
ALTER TABLE "torrent_info" ADD COLUMN IF NOT EXISTS "matchlab_file_revision" bigint NOT NULL DEFAULT 0;
ALTER TABLE "torrent_info" ADD COLUMN IF NOT EXISTS "matchlab_retry_at" timestamptz;
ALTER TABLE "torrent_info" ADD COLUMN IF NOT EXISTS "matchlab_parse_retry_at" timestamptz;
-- Counts MatchLab no-matches in a row, so their retries back off.
ALTER TABLE "torrent_info" ADD COLUMN IF NOT EXISTS "matchlab_retry_count" integer NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS "idx_torrent_info_matchlab_pending_unmapped" ON "torrent_info" ("parser_version", "hash")
  WHERE "matchlab_mapped_at" IS NULL AND "matchlab_retry_at" IS NULL;
CREATE INDEX IF NOT EXISTS "idx_torrent_info_matchlab_pending_retry" ON "torrent_info" ("parser_version", "matchlab_retry_at")
  WHERE "matchlab_mapped_at" IS NULL AND "matchlab_retry_at" IS NOT NULL;

CREATE INDEX IF NOT EXISTS "imdb_torrent_idx_hash" ON "imdb_torrent" ("hash");

CREATE INDEX IF NOT EXISTS "torrent_info_idx_unparsed" ON "torrent_info" ("created_at") WHERE "t_title" != "parser_input";

-- +goose Down
DROP INDEX IF EXISTS "torrent_info_idx_unparsed";
DROP INDEX IF EXISTS "imdb_torrent_idx_hash";
DROP INDEX IF EXISTS "idx_torrent_info_matchlab_pending_retry";
DROP INDEX IF EXISTS "idx_torrent_info_matchlab_pending_unmapped";

ALTER TABLE "torrent_info" DROP COLUMN IF EXISTS "matchlab_retry_count";
ALTER TABLE "torrent_info" DROP COLUMN IF EXISTS "matchlab_parse_retry_at";
ALTER TABLE "torrent_info" DROP COLUMN IF EXISTS "matchlab_retry_at";
ALTER TABLE "torrent_info" DROP COLUMN IF EXISTS "matchlab_file_revision";
ALTER TABLE "torrent_info" DROP COLUMN IF EXISTS "matchlab_mapped_at";
