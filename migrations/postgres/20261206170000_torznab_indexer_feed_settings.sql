-- Feed scraping and per-indexer settings for Torznab indexers.
--
-- Merges the fork's earlier scrape_feed, settings and feed_only migrations
-- and keeps their version, the last of the three. A database that ran only
-- some of them runs this one; every step is safe to repeat.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE "public"."torznab_indexer"
  ADD COLUMN IF NOT EXISTS "scrape_feed" boolean NOT NULL DEFAULT false;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE "public"."torznab_indexer"
  ADD COLUMN IF NOT EXISTS "settings" jsonb NOT NULL DEFAULT '{}';
-- +goose StatementEnd

-- Indexers that were feed-only (disabled with feed scraping) stay so. Only
-- when the column is added now, so a later choice is never overwritten.
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_schema = 'public' AND table_name = 'torznab_indexer' AND column_name = 'feed_only'
  ) THEN
    ALTER TABLE "public"."torznab_indexer" ADD COLUMN "feed_only" boolean NOT NULL DEFAULT false;
    UPDATE "public"."torznab_indexer" SET "feed_only" = true WHERE "disabled" AND "scrape_feed";
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE "public"."torznab_indexer"
  DROP COLUMN IF EXISTS "feed_only",
  DROP COLUMN IF EXISTS "settings",
  DROP COLUMN IF EXISTS "scrape_feed";
-- +goose StatementEnd
