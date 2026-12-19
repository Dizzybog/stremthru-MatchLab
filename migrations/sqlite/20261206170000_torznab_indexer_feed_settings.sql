-- Feed scraping and per-indexer settings for Torznab indexers.
--
-- Merges the fork's earlier scrape_feed, settings and feed_only migrations
-- and keeps their version, the last of the three. SQLite cannot add a column
-- only if it is missing, so a database that ran only some of them must first
-- be brought up to date with the release before this merge.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE `torznab_indexer`
  ADD COLUMN `scrape_feed` bool NOT NULL DEFAULT false;

ALTER TABLE `torznab_indexer`
  ADD COLUMN `settings` jsonb NOT NULL DEFAULT '{}';

ALTER TABLE `torznab_indexer`
  ADD COLUMN `feed_only` bool NOT NULL DEFAULT false;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE `torznab_indexer`
  DROP COLUMN `feed_only`;

ALTER TABLE `torznab_indexer`
  DROP COLUMN `settings`;

ALTER TABLE `torznab_indexer`
  DROP COLUMN `scrape_feed`;
-- +goose StatementEnd
