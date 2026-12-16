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
	// NoMatch removes torrents without an IMDb or AniDB match.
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

const purgeBatchSize = 500

// purgePause spaces batches out, so a purge never holds the database
// for long and live traffic keeps its share.
var purgePause = 200 * time.Millisecond

// PurgeTorrents removes the torrents opts selects from torrent_stream,
// torrent_info, imdb_torrent and anidb_torrent.
//
// NonVideo works through torrent_stream: torrents without rows there are
// never touched, nor are those whose known files are less than 90% of their
// size. TooSmall and NoMatch work through torrent_info. Each batch of
// purgeBatchSize hashes is removed in one short transaction. onProgress, if
// set, receives the running totals.
func PurgeTorrents(opts PurgeOptions, onProgress func(PurgeStats)) (PurgeStats, error) {
	var stats PurgeStats
	progress := func() {
		if onProgress != nil {
			onProgress(stats)
		}
		time.Sleep(purgePause)
	}
	// Both scans advance one batch per round, so every filter makes progress
	// from the start instead of the info filters waiting for all of
	// torrent_stream.
	streamDone, infoDone := !opts.NonVideo, !(opts.TooSmall || opts.NoMatch)
	streamAfter, infoAfter := "", ""
	for !streamDone || !infoDone {
		if !streamDone {
			hashes, err := listHashesAfter("SELECT DISTINCT h FROM "+ts.TableName+" WHERE h > ? ORDER BY h LIMIT ?", streamAfter)
			if err != nil {
				return stats, err
			}
			streamDone = len(hashes) < purgeBatchSize
			if len(hashes) > 0 {
				streamAfter = hashes[len(hashes)-1]
				stats.Checked += int64(len(hashes))
				remove, err := noVideoHashes(hashes)
				if err != nil {
					return stats, err
				}
				removed, err := deleteTorrents(remove)
				stats.NoVideo += removed
				if err != nil {
					return stats, err
				}
			}
		}
		if !infoDone {
			batch, err := listInfoAfter(infoAfter)
			if err != nil {
				return stats, err
			}
			infoDone = len(batch) < purgeBatchSize
			if len(batch) > 0 {
				infoAfter = batch[len(batch)-1].hash
				stats.Checked += int64(len(batch))
				small, unmatched, err := infoPurgeHashes(batch, opts)
				if err != nil {
					return stats, err
				}
				removed, err := deleteTorrents(small)
				stats.TooSmall += removed
				if err != nil {
					return stats, err
				}
				removed, err = deleteTorrents(unmatched)
				stats.NoMatch += removed
				if err != nil {
					return stats, err
				}
			}
		}
		progress()
	}
	return stats, nil
}

type purgeInfo struct {
	hash string
	size int64
	// pending: the mapper has not tried this torrent yet.
	pending bool
}

func listInfoAfter(after string) ([]purgeInfo, error) {
	// MatchLab marks a tried torrent in torrent_info; the built-in IMDb mapper
	// stores a row in imdb_torrent, with an empty tid when nothing matched.
	pending := "matchlab_mapped_at IS NULL AND matchlab_retry_count = 0"
	if !config.Integration.MatchLab.IsEnabled() {
		pending = "NOT EXISTS (SELECT 1 FROM imdb_torrent it WHERE it.hash = " + TableName + ".hash)"
	}
	rows, err := db.Query("SELECT hash, size, "+pending+" FROM "+TableName+
		" WHERE hash > ? ORDER BY hash LIMIT ?", after, purgeBatchSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	batch := []purgeInfo{}
	for rows.Next() {
		var info purgeInfo
		if err := rows.Scan(&info.hash, &info.size, &info.pending); err != nil {
			return nil, err
		}
		batch = append(batch, info)
	}
	return batch, rows.Err()
}

// infoPurgeHashes splits the batch into the torrents that are too small and
// those without a match. A torrent of unknown size is never too small. A
// torrent the mapper has not tried yet has no match only because it waits in
// the queue, so it is kept.
func infoPurgeHashes(batch []purgeInfo, opts PurgeOptions) (small, unmatched []string, err error) {
	var rest []string
	for _, info := range batch {
		if opts.TooSmall && info.size > 0 && info.size < PurgeMinSize {
			small = append(small, info.hash)
		} else if opts.NoMatch && !info.pending {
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

func listHashesAfter(query, after string) ([]string, error) {
	return listHashes(query, after, purgeBatchSize)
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
func noVideoHashes(hashes []string) ([]string, error) {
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
		return candidates, nil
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
	remove := candidates[:0]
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
