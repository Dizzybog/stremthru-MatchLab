package torrent_info

import (
	"fmt"
	"slices"
	"time"

	"github.com/MunifTanjim/stremthru/core"
	"github.com/MunifTanjim/stremthru/internal/config"
	"github.com/MunifTanjim/stremthru/internal/db"
	ts "github.com/MunifTanjim/stremthru/internal/torrent_stream"
	"github.com/MunifTanjim/stremthru/internal/util"
)

// PurgeOptions selects which torrents a purge removes.
type PurgeOptions struct {
	// NonVideo removes torrents whose files in torrent_stream hold no video.
	NonVideo bool `json:"non_video"`
	// TooSmall removes torrents of a known size under PurgeMinSize.
	TooSmall bool `json:"too_small"`
	// NoMatch removes torrents without an IMDb or AniDB match. A torrent
	// whose title gave a quality, resolution, season, episode or year is
	// kept: it looks like a release the mapper may still match.
	NoMatch bool `json:"no_match"`
}

// PurgeStats counts the torrents a purge looked at and removed.
type PurgeStats struct {
	Checked  int64 `json:"checked"`
	Skipped  int64 `json:"skipped"`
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

const purgeCheckTable = "torrent_purge_check"

// fingerprint names the filters of the torrent_info scan; a mark made under
// other filters does not count.
func (opts PurgeOptions) fingerprint() string {
	return fmt.Sprintf("too_small=%t,no_match=%t", opts.TooSmall, opts.NoMatch)
}

// PurgeTorrents removes the torrents opts selects from torrent_stream,
// torrent_info, imdb_torrent and anidb_torrent.
//
// NonVideo works through torrent_stream: torrents without rows there are
// never touched, nor are those whose known files are less than 90% of their
// size. TooSmall and NoMatch work through torrent_info. Each batch of
// purgeBatchSize hashes is removed in one short transaction. onProgress, if
// set, receives the running totals.
//
// A torrent kept for a lasting reason (it has a video, a known size, a
// match) is marked in torrent_purge_check. With skipCheckedWithin > 0, a
// torrent marked that recently under the same filters is skipped, so a daily
// run checks only new torrents and those due for a recheck. Torrents kept
// for a passing reason (part of a pack, unknown size, not tried by the
// mapper yet) are not marked and are checked again on the next run.
func PurgeTorrents(opts PurgeOptions, skipCheckedWithin time.Duration, onProgress func(PurgeStats)) (PurgeStats, error) {
	var stats PurgeStats
	worked := false
	progress := func() {
		if onProgress != nil {
			onProgress(stats)
		}
		if worked {
			time.Sleep(purgePause)
			worked = false
		}
	}
	var since time.Time
	if skipCheckedWithin > 0 {
		since = time.Now().Add(-skipCheckedWithin)
		// Marks of torrents removed elsewhere would otherwise stay forever.
		if _, err := db.Exec("DELETE FROM "+purgeCheckTable+" WHERE checked_at < ?", db.Timestamp{Time: since.Add(-skipCheckedWithin)}); err != nil {
			return stats, err
		}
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
				hashes, err = skipChecked(hashes, "stream", "", since, &stats)
				if err != nil {
					return stats, err
				}
			}
			if len(hashes) > 0 {
				worked = true
				stats.Checked += int64(len(hashes))
				remove, withVideo, err := noVideoHashes(hashes)
				if err != nil {
					return stats, err
				}
				removed, err := deleteTorrents(remove)
				stats.NoVideo += removed
				if err != nil {
					return stats, err
				}
				if err := markChecked(withVideo, "stream", ""); err != nil {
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
				hashes := make([]string, len(batch))
				for i, info := range batch {
					hashes[i] = info.hash
				}
				todo, err := skipChecked(hashes, "info", opts.fingerprint(), since, &stats)
				if err != nil {
					return stats, err
				}
				batch = slices.DeleteFunc(batch, func(info purgeInfo) bool { return !slices.Contains(todo, info.hash) })
			}
			if len(batch) > 0 {
				worked = true
				stats.Checked += int64(len(batch))
				small, unmatched, kept, err := infoPurgeHashes(batch, opts)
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
				if err := markChecked(kept, "info", opts.fingerprint()); err != nil {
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
	// parsed: the title parser has run on this torrent.
	parsed bool
	// releaseInfo: the parsed title has a quality, resolution, season,
	// episode or plausible year.
	releaseInfo bool
}

// purgeMinYear is the earliest year that counts as release info.
const purgeMinYear = 1900

// releaseInfoExpr is true for a torrent whose parsed title carries a
// quality, resolution, season, episode or a year between purgeMinYear and
// next year.
const releaseInfoExpr = "(quality != '' OR resolution != '' OR seasons != '' OR episodes != '' OR (year >= ? AND year <= ?))"

func listInfoAfter(after string) ([]purgeInfo, error) {
	// MatchLab marks a tried torrent in torrent_info; the built-in IMDb mapper
	// stores a row in imdb_torrent, with an empty tid when nothing matched.
	pending := "matchlab_mapped_at IS NULL AND matchlab_retry_count = 0"
	if !config.Integration.MatchLab.IsEnabled() {
		pending = "NOT EXISTS (SELECT 1 FROM imdb_torrent it WHERE it.hash = " + TableName + ".hash)"
	}
	rows, err := db.Query("SELECT hash, size, "+pending+", parsed_at IS NOT NULL, "+releaseInfoExpr+" FROM "+TableName+
		" WHERE hash > ? ORDER BY hash LIMIT ?", purgeMinYear, time.Now().Year()+1, after, purgeBatchSize)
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

// infoPurgeHashes splits the batch into the torrents that are too small,
// those without a match, and those kept for a lasting reason. A torrent of
// unknown size is never too small. A torrent the mapper has not tried yet
// has no match only because it waits in the queue, so it is kept, but not
// for a lasting reason; so is one the title parser has not run on yet. A
// torrent without a match whose title gave release info (quality,
// resolution, season, episode or year) is kept for a lasting reason.
func infoPurgeHashes(batch []purgeInfo, opts PurgeOptions) (small, unmatched, kept []string, err error) {
	var rest []string
	releaseInfo := map[string]bool{}
	// sizeKnown: the size filter is off, or kept the torrent for its size.
	sizeKnown := map[string]bool{}
	for _, info := range batch {
		sizeKnown[info.hash] = !opts.TooSmall || info.size > 0
		switch {
		case opts.TooSmall && info.size > 0 && info.size < PurgeMinSize:
			small = append(small, info.hash)
		case !opts.NoMatch:
			if sizeKnown[info.hash] {
				kept = append(kept, info.hash)
			}
		case !info.pending && info.parsed:
			rest = append(rest, info.hash)
			releaseInfo[info.hash] = info.releaseInfo
		}
	}
	if len(rest) == 0 {
		return small, nil, kept, nil
	}
	cond, args := db.InStringValues(rest)
	query := "SELECT hash FROM imdb_torrent WHERE hash " + cond + " AND tid NOT IN ('', '*')" +
		" UNION SELECT hash FROM anidb_torrent WHERE hash " + cond +
		" UNION SELECT h FROM " + ts.TableName + " WHERE h " + cond + " AND (sid NOT IN ('', '*') OR asid != '')"
	matched, err := listHashes(query, slices.Concat(args, args, args)...)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, hash := range rest {
		if !slices.Contains(matched, hash) && !releaseInfo[hash] {
			unmatched = append(unmatched, hash)
		} else if sizeKnown[hash] {
			kept = append(kept, hash)
		}
	}
	return small, unmatched, kept, nil
}

// skipChecked returns the hashes not marked for scan under opts since the
// given time, and counts the rest as skipped. A zero since skips nothing.
func skipChecked(hashes []string, scan, opts string, since time.Time, stats *PurgeStats) ([]string, error) {
	if since.IsZero() || len(hashes) == 0 {
		return hashes, nil
	}
	cond, args := db.InStringValues(hashes)
	marked, err := listHashes("SELECT hash FROM "+purgeCheckTable+" WHERE scan = ? AND opts = ? AND checked_at >= ? AND hash "+cond,
		append([]any{scan, opts, db.Timestamp{Time: since}}, args...)...)
	if err != nil {
		return nil, err
	}
	stats.Skipped += int64(len(marked))
	return slices.DeleteFunc(hashes, func(hash string) bool { return slices.Contains(marked, hash) }), nil
}

func markChecked(hashes []string, scan, opts string) error {
	if len(hashes) == 0 {
		return nil
	}
	now := db.Timestamp{Time: time.Now()}
	args := make([]any, 0, 4*len(hashes))
	for _, hash := range hashes {
		args = append(args, hash, scan, opts, now)
	}
	_, err := db.Exec("INSERT INTO "+purgeCheckTable+" (hash, scan, opts, checked_at) VALUES "+
		util.RepeatJoin("(?,?,?,?)", len(hashes), ",")+
		" ON CONFLICT (hash, scan) DO UPDATE SET opts = EXCLUDED.opts, checked_at = EXCLUDED.checked_at", args...)
	return err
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
// torrent_stream and no video among them, and those with a video. A torrent whose known files are
// less than 90% of its size is kept: DHT and indexers often store only some
// files of a torrent, and the rest may hold a video.
func noVideoHashes(hashes []string) (remove, withVideo []string, err error) {
	cond, args := db.InStringValues(hashes)
	rows, err := db.Query("SELECT h, p, s FROM "+ts.TableName+" WHERE h "+cond, args...)
	if err != nil {
		return nil, nil, err
	}
	hasVideo := map[string]bool{}
	knownSize := map[string]int64{}
	for rows.Next() {
		var hash, path string
		var size int64
		if err := rows.Scan(&hash, &path, &size); err != nil {
			rows.Close()
			return nil, nil, err
		}
		hasVideo[hash] = hasVideo[hash] || core.HasVideoExtension(path)
		knownSize[hash] += max(size, 0)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	candidates := []string{}
	for _, hash := range hashes {
		if video, known := hasVideo[hash]; known && !video {
			candidates = append(candidates, hash)
		} else if video {
			withVideo = append(withVideo, hash)
		}
	}
	if len(candidates) == 0 {
		return nil, withVideo, nil
	}
	cond, args = db.InStringValues(candidates)
	rows, err = db.Query("SELECT hash, size FROM "+TableName+" WHERE hash "+cond, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	partial := map[string]struct{}{}
	for rows.Next() {
		var hash string
		var size int64
		if err := rows.Scan(&hash, &size); err != nil {
			return nil, nil, err
		}
		if size > 0 && knownSize[hash] < size/10*9 {
			partial[hash] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	remove = candidates[:0]
	for _, hash := range candidates {
		if _, ok := partial[hash]; !ok {
			remove = append(remove, hash)
		}
	}
	return remove, withVideo, nil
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
		for _, table := range []string{TableName, "imdb_torrent", "anidb_torrent", purgeCheckTable} {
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
