-- +goose NO TRANSACTION
-- The full (parser_version, hash) index lets the planner walk every parsed
-- torrent in hash order to find a few pending ones, reading the whole table.
-- The pending queue is served by idx_torrent_info_matchlab_pending_fresh and
-- idx_torrent_info_matchlab_pending_retry; no query needs this index.

-- +goose Up
DROP INDEX CONCURRENTLY IF EXISTS idx_torrent_info_matchlab_parser_version;

-- +goose Down
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_torrent_info_matchlab_parser_version ON torrent_info (parser_version, hash);
