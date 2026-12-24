package torrent_info

import (
	"slices"
	"time"

	"github.com/MunifTanjim/stremthru/core"
	"github.com/MunifTanjim/stremthru/internal/config"
	"github.com/MunifTanjim/stremthru/internal/db"
	ts "github.com/MunifTanjim/stremthru/internal/torrent_stream"
)

// PurgeOptions selects which torrents a purge removes.
type PurgeOptions struct {
	// NonVideo removes torrents whose files in torrent_stream hold no video.
	NonVideo bool `json:"non_video"`
	// TooSmall removes torrents of a known size under PurgeMinSize.
	TooSmall bool `json:"too_small"`
	// NoMatch removes torrents without an IMDb or AniDB match. A torrent
	// whose title gave a quality, season or episode is kept: it looks like
	// a release the mapper may still match.
	NoMatch bool `json:"no_match"`
}

// PurgeStats counts the torrents a purge looked at and removed.
type PurgeStats struct {
	Checked  int64 `json:"checked"`
	NoVideo  int64 `json:"no_video"`
	TooSmall int64 `json:"too_small"`
	NoMatch  int64 `json:"no_match"`
}

// PurgeMinSize is the size under which TooSmall removes a torrent.
const PurgeMinSize = 15 * 1024 * 1024

// purgeBatchSize is how many rows a scan reads per batch.
var purgeBatchSize = 500

// purgePause spaces batches out, so a purge never holds the database
// for long and live traffic keeps its share.
var purgePause = 200 * time.Millisecond

// purgeScan lists one batch of hashes to check, and reports when it is done.
type purgeScan func() (hashes []string, done bool, err error)

// PurgeTorrents removes the torrents opts selects from torrent_stream,
// torrent_info, imdb_torrent and anidb_torrent.
//
// NonVideo works through torrent_stream: torrents without rows there are
// never touched, nor are those whose known files are less than 90% of their
// size. TooSmall and NoMatch work through torrent_info. Each batch of
// purgeBatchSize hashes is removed in one short transaction. onProgress, if
// set, receives the running totals.
//
// With a zero since, every torrent is checked. Otherwise only the torrents
// that changed at or after since: a new or updated row, new or changed
// files, a parse, or a mapper result. Those are the only changes that can
// turn a kept torrent into one to remove.
func PurgeTorrents(opts PurgeOptions, since time.Time, onProgress func(PurgeStats)) (PurgeStats, error) {
	var stats PurgeStats
	stream, info := opts.NonVideo, opts.TooSmall || opts.NoMatch

	type scan struct {
		next         purgeScan
		stream, info bool
	}
	scans := []scan{}
	if since.IsZero() {
		if stream {
			scans = append(scans, scan{hashScan("SELECT DISTINCT h FROM " + ts.TableName + " WHERE h > ? ORDER BY h LIMIT ?"), true, false})
		}
		if info {
			scans = append(scans, scan{hashScan("SELECT hash FROM " + TableName + " WHERE hash > ? ORDER BY hash LIMIT ?"), false, true})
		}
	} else {
		sources := [][3]string{
			{ts.TableName, ts.Column.UAt, ts.Column.Hash},
			{TableName, Column.UpdatedAt, Column.Hash},
			{TableName, Column.ParsedAt, Column.Hash},
		}
		// Without MatchLab, the built-in mapper records its result in imdb_torrent.
		if !config.Integration.MatchLab.IsEnabled() {
			sources = append(sources, [3]string{"imdb_torrent", "uat", "hash"})
		}
		for _, src := range sources {
			scans = append(scans, scan{changedScan(src[0], src[1], src[2], since), stream, info})
		}
	}

	// The scans advance one batch per round, so every filter makes progress
	// from the start instead of waiting for the others.
	done := make([]bool, len(scans))
	for remaining := len(scans); remaining > 0; {
		for i, sc := range scans {
			if done[i] {
				continue
			}
			hashes, last, err := sc.next()
			if err != nil {
				return stats, err
			}
			if last {
				done[i] = true
				remaining--
			}
			if len(hashes) == 0 {
				continue
			}
			stats.Checked += int64(len(hashes))
			if err := purgeHashes(hashes, opts, sc.stream, sc.info, &stats); err != nil {
				return stats, err
			}
			if onProgress != nil {
				onProgress(stats)
			}
			time.Sleep(purgePause)
		}
	}
	if onProgress != nil {
		onProgress(stats)
	}
	return stats, nil
}

// hashScan walks a table in hash order; query takes the last hash and a limit.
func hashScan(query string) purgeScan {
	after := ""
	return func() ([]string, bool, error) {
		hashes, err := listHashes(query, after, purgeBatchSize)
		if err != nil || len(hashes) == 0 {
			return nil, true, err
		}
		after = hashes[len(hashes)-1]
		return hashes, len(hashes) < purgeBatchSize, nil
	}
}

// changedScan walks the rows of table whose timestamp column is at or after
// since, in (timestamp, hash) order, and returns their distinct hashes. The row
// comparison resumes inside the index: rows written together share a timestamp,
// and must not be read again for every batch.
func changedScan(table, tsCol, hashCol string, since time.Time) purgeScan {
	at, after := db.Timestamp{Time: since}, ""
	query := "SELECT " + hashCol + ", " + tsCol + " FROM " + table +
		" WHERE (" + tsCol + ", " + hashCol + ") > (?, ?)" +
		" ORDER BY " + tsCol + ", " + hashCol + " LIMIT ?"
	return func() ([]string, bool, error) {
		rows, err := db.Query(query, at, after, purgeBatchSize)
		if err != nil {
			return nil, true, err
		}
		defer rows.Close()
		hashes, count := []string{}, 0
		for rows.Next() {
			var hash string
			var t db.Timestamp
			if err := rows.Scan(&hash, &t); err != nil {
				return nil, true, err
			}
			count++
			// A torrent's files share a timestamp, so its rows come together.
			if len(hashes) == 0 || hashes[len(hashes)-1] != hash {
				hashes = append(hashes, hash)
			}
			at, after = t, hash
		}
		if err := rows.Err(); err != nil {
			return nil, true, err
		}
		return hashes, count < purgeBatchSize, nil
	}
}

// purgeHashes removes, of the hashes given, those the selected filters catch.
func purgeHashes(hashes []string, opts PurgeOptions, stream, info bool, stats *PurgeStats) error {
	if stream {
		remove, err := noVideoHashes(hashes)
		if err != nil {
			return err
		}
		removed, err := deleteTorrents(remove)
		stats.NoVideo += removed
		if err != nil {
			return err
		}
		if info && len(remove) > 0 {
			hashes = slices.DeleteFunc(slices.Clone(hashes), func(hash string) bool { return slices.Contains(remove, hash) })
		}
	}
	if !info || len(hashes) == 0 {
		return nil
	}
	batch, err := listInfo(hashes)
	if err != nil {
		return err
	}
	small, unmatched, err := infoPurgeHashes(batch, opts)
	if err != nil {
		return err
	}
	removed, err := deleteTorrents(small)
	stats.TooSmall += removed
	if err != nil {
		return err
	}
	removed, err = deleteTorrents(unmatched)
	stats.NoMatch += removed
	return err
}

// purgeInfo is what the TooSmall and NoMatch filters need to know of a torrent.
type purgeInfo struct {
	hash string
	size int64
	// pending: the mapper has not tried this torrent yet.
	pending bool
	// parsed: the title parser has run on this torrent.
	parsed bool
	// releaseInfo: the parsed title has a quality, season or episode.
	releaseInfo bool
}

// releaseInfoExpr is true for a torrent whose parsed title carries a
// quality, season or episode.
const releaseInfoExpr = "(quality != '' OR seasons != '' OR episodes != '')"

// listInfo reads the purgeInfo of the hashes that are in torrent_info.
func listInfo(hashes []string) ([]purgeInfo, error) {
	// MatchLab marks a tried torrent in torrent_info; the built-in IMDb mapper
	// stores a row in imdb_torrent, with an empty tid when nothing matched.
	pending := "matchlab_mapped_at IS NULL AND matchlab_retry_count = 0"
	if !config.Integration.MatchLab.IsEnabled() {
		pending = "NOT EXISTS (SELECT 1 FROM imdb_torrent it WHERE it.hash = " + TableName + ".hash)"
	}
	cond, args := db.InStringValues(hashes)
	rows, err := db.Query("SELECT hash, size, "+pending+", parsed_at IS NOT NULL, "+releaseInfoExpr+" FROM "+TableName+
		" WHERE hash "+cond, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	batch := []purgeInfo{}
	for rows.Next() {
		var info purgeInfo
		if err := rows.Scan(&info.hash, &info.size, &info.pending, &info.parsed, &info.releaseInfo); err != nil {
			return nil, err
		}
		batch = append(batch, info)
	}
	return batch, rows.Err()
}

// infoPurgeHashes splits the batch into the torrents that are too small and
// those without a match. A torrent of unknown size is never too small. A
// torrent the mapper has not tried yet has no match only because it waits in
// the queue, so it is kept; so is one the title parser has not run on yet,
// and one whose title gave release info (quality, season or episode).
func infoPurgeHashes(batch []purgeInfo, opts PurgeOptions) (small, unmatched []string, err error) {
	var rest []string
	for _, info := range batch {
		switch {
		case opts.TooSmall && info.size > 0 && info.size < PurgeMinSize:
			small = append(small, info.hash)
		case opts.NoMatch && !info.pending && info.parsed && !info.releaseInfo:
			rest = append(rest, info.hash)
		}
	}
	if len(rest) == 0 {
		return small, nil, nil
	}
	cond, args := db.InStringValues(rest)
	query := "SELECT hash FROM imdb_torrent WHERE hash " + cond + " AND tid NOT IN ('', '*')" +
		" UNION SELECT hash FROM anidb_torrent WHERE hash " + cond +
		" UNION SELECT h FROM " + ts.TableName + " WHERE h " + cond + " AND (sid NOT IN ('', '*') OR asid != '')"
	matched, err := listHashes(query, slices.Concat(args, args, args)...)
	if err != nil {
		return nil, nil, err
	}
	for _, hash := range rest {
		if !slices.Contains(matched, hash) {
			unmatched = append(unmatched, hash)
		}
	}
	return small, unmatched, nil
}

func listHashes(query string, args ...any) ([]string, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hashes := []string{}
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, err
		}
		hashes = append(hashes, hash)
	}
	return hashes, rows.Err()
}

// noVideoHashes returns the hashes, of those given, that have files in
// torrent_stream and no video among them. A torrent whose known files are
// less than 90% of its size is kept: DHT and indexers often store only some
// files of a torrent, and the rest may hold a video.
func noVideoHashes(hashes []string) (remove []string, err error) {
	cond, args := db.InStringValues(hashes)
	rows, err := db.Query("SELECT h, p, s FROM "+ts.TableName+" WHERE h "+cond, args...)
	if err != nil {
		return nil, err
	}
	hasVideo := map[string]bool{}
	knownSize := map[string]int64{}
	for rows.Next() {
		var hash, path string
		var size int64
		if err := rows.Scan(&hash, &path, &size); err != nil {
			rows.Close()
			return nil, err
		}
		hasVideo[hash] = hasVideo[hash] || core.HasVideoExtension(path)
		knownSize[hash] += max(size, 0)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	candidates := []string{}
	for _, hash := range hashes {
		if video, known := hasVideo[hash]; known && !video {
			candidates = append(candidates, hash)
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	cond, args = db.InStringValues(candidates)
	rows, err = db.Query("SELECT hash, size FROM "+TableName+" WHERE hash "+cond, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	partial := map[string]struct{}{}
	for rows.Next() {
		var hash string
		var size int64
		if err := rows.Scan(&hash, &size); err != nil {
			return nil, err
		}
		if size > 0 && knownSize[hash] < size/10*9 {
			partial[hash] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	remove = candidates[:0]
	for _, hash := range candidates {
		if _, ok := partial[hash]; !ok {
			remove = append(remove, hash)
		}
	}
	return remove, nil
}

// deleteTorrents removes the torrents from all four tables in one
// transaction, and returns how many it removed.
func deleteTorrents(hashes []string) (int64, error) {
	if len(hashes) == 0 {
		return 0, nil
	}
	hashes = slices.Sorted(slices.Values(hashes))
	var deletedFiles []ts.InsertData
	err := db.RetryOnBusy(func() error {
		deletedFiles = deletedFiles[:0]
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		cond, args := db.InStringValues(hashes)
		// torrent_stream before torrent_info, the lock order of the writers.
		rows, err := tx.Query("DELETE FROM "+ts.TableName+" WHERE h "+cond+" RETURNING h, p", args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var item ts.InsertData
			if err := rows.Scan(&item.Hash, &item.Path); err != nil {
				rows.Close()
				return err
			}
			deletedFiles = append(deletedFiles, item)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, table := range []string{TableName, "imdb_torrent", "anidb_torrent"} {
			if _, err := tx.Exec("DELETE FROM "+table+" WHERE hash "+cond, args...); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
	if err != nil {
		return 0, err
	}
	// The write caches must not skip these torrents when they are seen again.
	ts.ForgetRecords(deletedFiles)
	for _, hash := range hashes {
		prevRecordCache.Remove(hash)
		ts.InvalidateFilesByHash(hash)
	}
	log.Info("purge removed torrents", "count", len(hashes), "first", hashes[0], "last", hashes[len(hashes)-1])
	return int64(len(hashes)), nil
}
