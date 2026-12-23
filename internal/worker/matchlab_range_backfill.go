package worker

import (
	"regexp"
	"slices"
	"time"

	"github.com/MunifTanjim/stremthru/core"
	"github.com/MunifTanjim/stremthru/internal/db"
	"github.com/MunifTanjim/stremthru/internal/kv"
	"github.com/MunifTanjim/stremthru/internal/logger"
	"github.com/MunifTanjim/stremthru/internal/torrent_info"
	"github.com/MunifTanjim/stremthru/internal/torrent_stream"
)

// Before matchlab.Response.FileSID, a file MatchLab matched to a few
// episodes, such as S01E01-E02, was stored with the unmatched SID "*", so
// Stremio never found it. This one-time job finds the mapped torrents with
// such a file and requeues them for MatchLab, which stores the first episode.

var matchLabRangeBackfillLog = logger.Scoped("worker/matchlab-range-backfill")

var matchLabRangeBackfillState = kv.NewKVStore[bool](&kv.KVStoreConfig{
	Type: "maintenance:matchlab-range-backfill",
})

// multiEpisodeFileRegex finds a file name holding a few episodes:
// S01E01-E02, S01E01E02, S01E01-02 or 1x01-02.
var multiEpisodeFileRegex = regexp.MustCompile(`(?i)(?:s\d{1,2}[ ._]?e\d{1,3}(?:[ ._]?-[ ._]?e?|[ ._]?e)\d{1,3}|\b\d{1,2}x\d{1,3}-\d{1,3})(?:\D|$)`)

const matchLabRangeBackfillBatchSize = 5000

var matchLabRangeBackfillPause = 200 * time.Millisecond

func isMultiEpisodeFile(path string) bool {
	return core.HasVideoExtension(path) && multiEpisodeFileRegex.MatchString(path)
}

// runMatchLabRangeBackfill requeues the affected torrents once. It walks
// torrent_stream in primary key order, so it never sorts the table, and
// returns how many torrents it requeued.
func runMatchLabRangeBackfill() (int, error) {
	done := false
	if err := matchLabRangeBackfillState.GetValue("done", &done); err != nil || done {
		return 0, err
	}
	lock := db.NewAdvisoryLock("maintenance", "matchlab-range-backfill")
	if lock == nil || !lock.TryAcquire() {
		if lock != nil {
			_ = lock.ReleaseAll()
		}
		return 0, nil // another replica runs it
	}
	defer lock.ReleaseAll()

	requeued := 0
	afterHash, afterPath := "", ""
	for {
		rows, err := db.Query("SELECT h, p, sid FROM "+torrent_stream.TableName+
			" WHERE (h, p) > (?, ?) ORDER BY h, p LIMIT ?", afterHash, afterPath, matchLabRangeBackfillBatchSize)
		if err != nil {
			return requeued, err
		}
		count := 0
		candidates := []string{}
		for rows.Next() {
			var hash, path, sid string
			if err := rows.Scan(&hash, &path, &sid); err != nil {
				rows.Close()
				return requeued, err
			}
			count++
			afterHash, afterPath = hash, path
			if sid == "*" && isMultiEpisodeFile(path) && !slices.Contains(candidates, hash) {
				candidates = append(candidates, hash)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return requeued, err
		}

		if len(candidates) > 0 {
			// Only torrents MatchLab matched: others are queued already.
			cond, args := db.InStringValues(candidates)
			mapped, err := listStrings("SELECT hash FROM "+torrent_info.TableName+
				" WHERE matchlab_mapped_at IS NOT NULL AND hash "+cond, args...)
			if err != nil {
				return requeued, err
			}
			if len(mapped) > 0 {
				if err := torrent_info.ResetMatchLabMappingsByHashes(mapped, false); err != nil {
					return requeued, err
				}
				requeued += len(mapped)
				matchLabRangeBackfillLog.Info("requeued torrents with a multi-episode file", "count", len(mapped), "total", requeued)
			}
		}
		if count < matchLabRangeBackfillBatchSize {
			break
		}
		time.Sleep(matchLabRangeBackfillPause)
	}
	return requeued, matchLabRangeBackfillState.Set("done", true)
}

func listStrings(query string, args ...any) ([]string, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []string{}
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

// startMatchLabRangeBackfill runs the backfill in the background at startup.
func startMatchLabRangeBackfill() {
	go func() {
		started := time.Now()
		requeued, err := runMatchLabRangeBackfill()
		if err != nil {
			matchLabRangeBackfillLog.Error("multi-episode file backfill failed; it runs again at the next start", "error", err)
			return
		}
		if requeued > 0 {
			matchLabRangeBackfillLog.Info("multi-episode file backfill done", "requeued", requeued, "elapsed", time.Since(started).String())
		}
	}()
}
