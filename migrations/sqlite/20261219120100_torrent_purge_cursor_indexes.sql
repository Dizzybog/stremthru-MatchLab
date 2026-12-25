-- The daily torrent purge reads only rows changed since its last run, in
-- (timestamp, hash) order.

-- +goose Up
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS `torrent_info_idx_updated_at` ON `torrent_info` (`updated_at`, `hash`);

CREATE INDEX IF NOT EXISTS `torrent_info_idx_parsed_at` ON `torrent_info` (`parsed_at`, `hash`);

CREATE INDEX IF NOT EXISTS `torrent_stream_idx_uat` ON `torrent_stream` (`uat`, `h`);

CREATE INDEX IF NOT EXISTS `imdb_torrent_idx_uat` ON `imdb_torrent` (`uat`, `hash`);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS `imdb_torrent_idx_uat`;

DROP INDEX IF EXISTS `torrent_stream_idx_uat`;

DROP INDEX IF EXISTS `torrent_info_idx_parsed_at`;

DROP INDEX IF EXISTS `torrent_info_idx_updated_at`;
-- +goose StatementEnd
