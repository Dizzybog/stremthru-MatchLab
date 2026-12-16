-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS "public"."torrent_purge_check" (
    "hash" text NOT NULL,
    "scan" text NOT NULL,
    "opts" text NOT NULL,
    "checked_at" timestamptz NOT NULL,

    PRIMARY KEY ("hash", "scan")
);

-- Pruning old marks.
CREATE INDEX IF NOT EXISTS "torrent_purge_check_idx_checked_at" ON "torrent_purge_check" ("checked_at");
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS "public"."torrent_purge_check";
-- +goose StatementEnd
