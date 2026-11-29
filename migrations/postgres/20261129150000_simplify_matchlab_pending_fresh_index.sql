-- +goose NO TRANSACTION
-- The pending-fresh index's predicate included t_title = parser_input. On
-- some databases Postgres cannot prove that predicate from the queue query
-- (the query shows t_title = (parser_input)::text), so it never uses the
-- index and walks the whole table instead. A predicate of IS NULL tests is
-- always provable; t_title = parser_input stays in the query as a filter on
-- the few unmapped rows. CONCURRENTLY keeps the table writable meanwhile.

-- +goose Up
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_torrent_info_matchlab_pending_unmapped ON torrent_info (parser_version, hash)
  WHERE matchlab_mapped_at IS NULL AND matchlab_retry_at IS NULL;
DROP INDEX CONCURRENTLY IF EXISTS idx_torrent_info_matchlab_pending_fresh;

-- +goose Down
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_torrent_info_matchlab_pending_fresh ON torrent_info (parser_version, hash)
  WHERE matchlab_mapped_at IS NULL AND matchlab_retry_at IS NULL AND t_title = parser_input;
DROP INDEX CONCURRENTLY IF EXISTS idx_torrent_info_matchlab_pending_unmapped;
