package torrent_info

import (
	"slices"
	"time"

	"github.com/MunifTanjim/stremthru/core"
	"github.com/MunifTanjim/stremthru/internal/db"
	ts "github.com/MunifTanjim/stremthru/internal/torrent_stream"
)

// NonVideoPurgeStats counts the torrents a purge looked at and removed.
type NonVideoPurgeStats struct {
	Checked int64 `json:"checked"`
	NoVideo int64 `json:"no_video"`
}

const nonVideoPurgeBatchSize = 500

// nonVideoPurgePause spaces batches out, so a purge never holds the database
// for long and live traffic keeps its share.
var nonVideoPurgePause = 200 * time.Millisecond

// PurgeNonVideoTorrents removes, from torrent_stream, torrent_info, imdb_torrent and
// anidb_torrent, the torrents whose files in torrent_stream hold no video.
// Torrents without rows in torrent_stream are never touched, nor are those
// whose known files are less than 90% of their size.
//
// It works through torrent_stream in hash order, nonVideoPurgeBatchSize hashes
// per short transaction. onProgress, if set, receives the running totals.
func PurgeNonVideoTorrents(onProgress func(NonVideoPurgeStats)) (NonVideoPurgeStats, error) {
	var stats NonVideoPurgeStats
	after := ""
	for {
		hashes, err := listHashesAfter("SELECT DISTINCT h FROM "+ts.TableName+" WHERE h > ? ORDER BY h LIMIT ?", after)
		if err != nil {
			return stats, err
		}
		if len(hashes) == 0 {
			return stats, nil
		}
		after = hashes[len(hashes)-1]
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
		if onProgress != nil {
			onProgress(stats)
		}
		time.Sleep(nonVideoPurgePause)
	}
}

func listHashesAfter(query, after string) ([]string, error) {
	rows, err := db.Query(query, after, nonVideoPurgeBatchSize)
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
	log.Info("non-video purge removed torrents", "count", len(hashes), "first", hashes[0], "last", hashes[len(hashes)-1])
	return int64(len(hashes)), nil
}
