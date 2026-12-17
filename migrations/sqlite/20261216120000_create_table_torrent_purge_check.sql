-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS `torrent_purge_check` (
    `hash` varchar NOT NULL,
    `scan` varchar NOT NULL,
    `opts` varchar NOT NULL,
    `checked_at` datetime NOT NULL,

    PRIMARY KEY (`hash`, `scan`)
);

-- Pruning old marks.
CREATE INDEX IF NOT EXISTS `torrent_purge_check_idx_checked_at` ON `torrent_purge_check` (`checked_at`);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS `torrent_purge_check`;
-- +goose StatementEnd
