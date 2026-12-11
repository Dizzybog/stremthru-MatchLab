-- +goose Up
-- +goose StatementBegin
-- The 'english' configuration drops stop words, so a title such as "From" or
-- "It" had an empty search vector and could not be found. It also stems words,
-- so the stored vectors must be rebuilt for 'simple' queries to match.
CREATE OR REPLACE FUNCTION imdb_title_update_search_vector() RETURNS trigger AS $$
BEGIN
  NEW."search_vector" := to_tsvector(
    'simple',
    coalesce(NEW."title", '') || ' ' ||
    coalesce(NEW."orig_title", '') || ' ' ||
    coalesce(NEW."type", '') || ' ' ||
    NEW."year"::text
  );
  RETURN NEW;
END;
$$ LANGUAGE 'plpgsql';

-- Rebuilding the GIN index once is much faster than updating it per row.
DROP INDEX IF EXISTS "imdb_title_idx_search_vector";
-- The trigger computes the new vector.
UPDATE "public"."imdb_title" SET "search_vector" = NULL;
CREATE INDEX "imdb_title_idx_search_vector" ON "public"."imdb_title" USING GIN ("search_vector");
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION imdb_title_update_search_vector() RETURNS trigger AS $$
BEGIN
  NEW."search_vector" := to_tsvector(
    'english',
    coalesce(NEW."title", '') || ' ' ||
    coalesce(NEW."orig_title", '') || ' ' ||
    coalesce(NEW."type", '') || ' ' ||
    NEW."year"::text
  );
  RETURN NEW;
END;
$$ LANGUAGE 'plpgsql';

DROP INDEX IF EXISTS "imdb_title_idx_search_vector";
UPDATE "public"."imdb_title" SET "search_vector" = NULL;
CREATE INDEX "imdb_title_idx_search_vector" ON "public"."imdb_title" USING GIN ("search_vector");
-- +goose StatementEnd
