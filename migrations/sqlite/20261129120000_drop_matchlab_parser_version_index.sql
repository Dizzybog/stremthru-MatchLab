-- The pending queue is served by idx_torrent_info_matchlab_pending_fresh and
-- idx_torrent_info_matchlab_pending_retry; no query needs this index.

-- +goose Up
DROP INDEX IF EXISTS idx_torrent_info_matchlab_parser_version;

-- +goose Down
CREATE INDEX IF NOT EXISTS idx_torrent_info_matchlab_parser_version ON torrent_info (parser_version, hash);
