-- MatchLab mapping state on torrent_info, and the indexes of the mapping and
-- parsing queues.
--
-- Merges the fork's earlier matchlab mapping state, retry count, pending
-- queue index and unparsed/unmapped index migrations, and keeps their
-- version, the last of them. SQLite cannot add a column only if it is
-- missing, so a database that ran only some of them must first be brought up
-- to date with the release before this merge.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE torrent_info ADD COLUMN matchlab_mapped_at datetime;
ALTER TABLE torrent_info ADD COLUMN matchlab_file_revision integer NOT NULL DEFAULT 0;
ALTER TABLE torrent_info ADD COLUMN matchlab_retry_at datetime;
ALTER TABLE torrent_info ADD COLUMN matchlab_parse_retry_at datetime;
-- Counts MatchLab no-matches in a row, so their retries back off.
ALTER TABLE `torrent_info` ADD COLUMN `matchlab_retry_count` integer NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS idx_torrent_info_matchlab_pending_unmapped ON torrent_info (parser_version, hash)
  WHERE matchlab_mapped_at IS NULL AND matchlab_retry_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_torrent_info_matchlab_pending_retry ON torrent_info (parser_version, matchlab_retry_at)
  WHERE matchlab_mapped_at IS NULL AND matchlab_retry_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS `imdb_torrent_idx_hash` ON `imdb_torrent` (`hash`);

CREATE INDEX IF NOT EXISTS `torrent_info_idx_unparsed` ON `torrent_info` (`created_at`) WHERE `t_title` != `parser_input`;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS `torrent_info_idx_unparsed`;
DROP INDEX IF EXISTS `imdb_torrent_idx_hash`;
DROP INDEX IF EXISTS `idx_torrent_info_matchlab_pending_retry`;
DROP INDEX IF EXISTS `idx_torrent_info_matchlab_pending_unmapped`;

ALTER TABLE `torrent_info` DROP COLUMN `matchlab_retry_count`;
ALTER TABLE `torrent_info` DROP COLUMN `matchlab_parse_retry_at`;
ALTER TABLE `torrent_info` DROP COLUMN `matchlab_retry_at`;
ALTER TABLE `torrent_info` DROP COLUMN `matchlab_file_revision`;
ALTER TABLE `torrent_info` DROP COLUMN `matchlab_mapped_at`;
-- +goose StatementEnd
