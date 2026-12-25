-- +goose Up
-- +goose StatementBegin
ALTER TABLE "public"."torznab_indexer"
  ADD COLUMN IF NOT EXISTS "scrape_feed" boolean NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS "feed_only" boolean NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS "settings" jsonb NOT NULL DEFAULT '{}';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE "public"."torznab_indexer"
  DROP COLUMN IF EXISTS "settings",
  DROP COLUMN IF EXISTS "feed_only",
  DROP COLUMN IF EXISTS "scrape_feed";
-- +goose StatementEnd
