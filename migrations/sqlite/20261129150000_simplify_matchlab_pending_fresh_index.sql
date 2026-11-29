-- Same index as on Postgres: a predicate of IS NULL tests only, with
-- t_title = parser_input left to the queue query as a filter.

-- +goose Up
CREATE INDEX IF NOT EXISTS idx_torrent_info_matchlab_pending_unmapped ON torrent_info (parser_version, hash)
  WHERE matchlab_mapped_at IS NULL AND matchlab_retry_at IS NULL;
-- Superseded queue indexes, including earlier ones a database may still have.
DROP INDEX IF EXISTS idx_torrent_info_matchlab_pending_fresh;
DROP INDEX IF EXISTS idx_torrent_info_matchlab_pending;
DROP INDEX IF EXISTS idx_torrent_info_matchlab_parser_version;

-- +goose Down
CREATE INDEX IF NOT EXISTS idx_torrent_info_matchlab_pending_fresh ON torrent_info (parser_version, hash)
  WHERE matchlab_mapped_at IS NULL AND matchlab_retry_at IS NULL AND t_title = parser_input;
DROP INDEX IF EXISTS idx_torrent_info_matchlab_pending_unmapped;
