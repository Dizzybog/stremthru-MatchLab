-- +goose Up
-- +goose StatementBegin
ALTER TABLE `torznab_indexer`
  ADD COLUMN `scrape_feed` bool NOT NULL DEFAULT false;

ALTER TABLE `torznab_indexer`
  ADD COLUMN `feed_only` bool NOT NULL DEFAULT false;

ALTER TABLE `torznab_indexer`
  ADD COLUMN `settings` jsonb NOT NULL DEFAULT '{}';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE `torznab_indexer`
  DROP COLUMN `settings`;

ALTER TABLE `torznab_indexer`
  DROP COLUMN `feed_only`;

ALTER TABLE `torznab_indexer`
  DROP COLUMN `scrape_feed`;
-- +goose StatementEnd
