package torrent_info

import (
	"github.com/MunifTanjim/stremthru/internal/db"
)

// MatchLabResetStats reports how many torrents the reset actually touched.
type MatchLabResetStats struct {
	Torrents int64 `json:"torrents"`
}

// matchLabResetBatchSize bounds how many torrent_info rows one reset batch
// rewrites, and so how long it holds their locks.
const matchLabResetBatchSize = 5000

// matchLabResetMaxPasses bounds the passes over the table: retries scheduled
// by the workers during the reset must not keep it running.
const matchLabResetMaxPasses = 5

// ResetAllMatchLabMappings only invalidates MatchLab's per-torrent processing
// state. It does not touch imdb_torrent, anidb_torrent or torrent_stream: the
// mapping worker replaces the identities of each torrent as it reprocesses it.
// Only rows that hold MatchLab state (or, with includeParsing, parser state)
// are rewritten: an already-pending row has nothing to reset. Rewritten rows
// get a new revision, so an older in-flight response cannot commit for them.
func ResetAllMatchLabMappings(includeParsing bool) (MatchLabResetStats, error) {
	return resetAllMatchLabMappings(includeParsing, matchLabResetBatchSize, nil)
}

// resetAllMatchLabMappings resets batchSize rows per statement, in hash order.
// On PostgreSQL a batch skips rows another writer has locked, so it never
// waits for a lock and cannot deadlock; the next pass takes them. Only state
// from before the reset started is reset: a torrent the workers map (or parse)
// again meanwhile keeps that new result. The start time comes from the
// database clock, which also stamps mapped_at and parsed_at.
// onProgress, if set, receives the running total after every batch.
func resetAllMatchLabMappings(
	includeParsing bool, batchSize int, onProgress func(MatchLabResetStats),
) (MatchLabResetStats, error) {
	var stats MatchLabResetStats
	var started db.Timestamp
	if err := db.QueryRow("SELECT " + db.CurrentTimestamp).Scan(&started); err != nil {
		return stats, err
	}
	set := "matchlab_mapped_at = NULL, matchlab_retry_at = NULL, matchlab_retry_count = 0, " +
		"matchlab_parse_retry_at = NULL, matchlab_file_revision = matchlab_file_revision + 1"
	holds := "(matchlab_mapped_at <= ? OR (matchlab_mapped_at IS NULL AND " +
		"(matchlab_retry_at IS NOT NULL OR matchlab_parse_retry_at IS NOT NULL))"
	args := []any{started}
	if includeParsing {
		set += ", parser_version = 0, parser_input = '', parsed_at = NULL"
		holds += " OR parsed_at <= ? OR (parsed_at IS NULL AND (parser_version != 0 OR parser_input != ''))"
		args = append(args, started)
	}
	skipLocked := ""
	if db.Dialect == db.DBDialectPostgres {
		skipLocked = " FOR UPDATE SKIP LOCKED"
	}
	query := "WITH batch AS (SELECT hash FROM torrent_info WHERE hash > ? AND " + holds + ") ORDER BY hash LIMIT ?" + skipLocked + ")" +
		" UPDATE torrent_info SET " + set + " WHERE hash IN (SELECT hash FROM batch) RETURNING hash"

	for range matchLabResetMaxPasses {
		before := stats.Torrents
		for after := ""; ; {
			count, last, err := resetMatchLabBatch(query, append(append([]any{after}, args...), batchSize))
			if err != nil {
				return stats, err
			}
			if count == 0 {
				break
			}
			stats.Torrents += count
			after = last
			if onProgress != nil {
				onProgress(stats)
			}
		}
		if stats.Torrents == before {
			break
		}
	}
	return stats, nil
}

// resetMatchLabBatch returns how many rows the batch reset, and its last hash.
func resetMatchLabBatch(query string, args []any) (count int64, last string, err error) {
	err = db.RetryOnBusy(func() error {
		count, last = 0, ""
		rows, err := db.QueryPrimary(query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var hash string
			if err := rows.Scan(&hash); err != nil {
				return err
			}
			count++
			last = max(last, hash)
		}
		return rows.Err()
	})
	return count, last, err
}
