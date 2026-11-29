-- +goose NO TRANSACTION
-- The pending-fresh index's predicate included t_title = parser_input. On
-- some databases Postgres cannot prove that predicate from the queue query
-- (the query shows t_title = (parser_input)::text), so it never uses the
-- index and walks the whole table instead. A predicate of IS NULL tests is
-- always provable; t_title = parser_input stays in the query as a filter on
-- the few unmapped rows. CONCURRENTLY keeps the table writable meanwhile.

-- +goose Up

-- An interrupted CREATE or REINDEX INDEX CONCURRENTLY leaves an invalid
-- index behind (e.g. *_ccnew, *_ccnew1, *_ccold). Postgres never reads it
-- but may keep writing to it, and CREATE INDEX IF NOT EXISTS would skip a
-- same-named invalid index. Invalid indexes are dropped first; dropping one
-- only touches the catalog, so the brief table lock is not held for long.
-- +goose StatementBegin
DO $$
DECLARE
  leftover regclass;
BEGIN
  FOR leftover IN
    SELECT i.indexrelid::regclass FROM pg_index i
    JOIN pg_class c ON c.oid = i.indexrelid
    WHERE i.indrelid = 'torrent_info'::regclass AND NOT i.indisvalid
      AND c.relname LIKE 'idx\_torrent\_info\_matchlab\_%'
  LOOP
    EXECUTE format('DROP INDEX IF EXISTS %s', leftover);
  END LOOP;
END
$$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_torrent_info_matchlab_pending_unmapped ON torrent_info (parser_version, hash)
  WHERE matchlab_mapped_at IS NULL AND matchlab_retry_at IS NULL;

-- Superseded queue indexes: the pending-fresh index this replaces, and the
-- earlier ones in case a database still has them.
DROP INDEX CONCURRENTLY IF EXISTS idx_torrent_info_matchlab_pending_fresh;
DROP INDEX CONCURRENTLY IF EXISTS idx_torrent_info_matchlab_pending;
DROP INDEX CONCURRENTLY IF EXISTS idx_torrent_info_matchlab_parser_version;

-- +goose Down
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_torrent_info_matchlab_pending_fresh ON torrent_info (parser_version, hash)
  WHERE matchlab_mapped_at IS NULL AND matchlab_retry_at IS NULL AND t_title = parser_input;
DROP INDEX CONCURRENTLY IF EXISTS idx_torrent_info_matchlab_pending_unmapped;
