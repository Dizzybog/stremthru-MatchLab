package torrent_info

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MunifTanjim/stremthru/internal/config"
	"github.com/MunifTanjim/stremthru/internal/db"
	"github.com/stretchr/testify/require"
)

type purgeTestFile struct {
	path      string
	size      int64
	sid, asid string
}

func insertPurgeTestTorrent(t *testing.T, digit, title string, size int64, tids []string, anidb bool, files ...purgeTestFile) string {
	t.Helper()
	hash := strings.Repeat(digit, 40)
	_, err := db.Exec("INSERT INTO torrent_info (hash, t_title, size, src, parsed_at) VALUES (?, ?, ?, 'dht', ?)", hash, title, size, db.Timestamp{Time: time.Now()})
	require.NoError(t, err)
	for _, tid := range tids {
		_, err := db.Exec("INSERT INTO imdb_torrent (hash, tid) VALUES (?, ?)", hash, tid)
		require.NoError(t, err)
	}
	if anidb {
		_, err := db.Exec("INSERT INTO anidb_torrent (tid, hash, s_type, s, ep_start, ep_end, eps) VALUES ('42', ?, 'ani', 1, 1, 1, '1')", hash)
		require.NoError(t, err)
	}
	for i, f := range files {
		_, err := db.Exec("INSERT INTO torrent_stream (h, p, i, s, sid, asid, src) VALUES (?, ?, ?, ?, ?, ?, 'dht')", hash, f.path, i, f.size, f.sid, f.asid)
		require.NoError(t, err)
	}
	return hash
}

func torrentRowCount(t *testing.T, hash string) int {
	t.Helper()
	total := 0
	for _, q := range []string{
		"SELECT COUNT(*) FROM torrent_info WHERE hash = ?",
		"SELECT COUNT(*) FROM torrent_stream WHERE h = ?",
		"SELECT COUNT(*) FROM imdb_torrent WHERE hash = ?",
		"SELECT COUNT(*) FROM anidb_torrent WHERE hash = ?",
	} {
		var n int
		require.NoError(t, db.QueryRow(q, hash).Scan(&n))
		total += n
	}
	return total
}

func TestPurgeTorrents(t *testing.T) {
	setupTestDB(t)
	prevPause := purgePause
	purgePause = 0
	t.Cleanup(func() { purgePause = prevPause })

	video := purgeTestFile{path: "/Movie.mkv", size: 1000, sid: "*"}
	nfo := purgeTestFile{path: "/Movie.nfo", size: 10, sid: "*"}

	removed := map[string]string{
		"no video, mapped":  insertPurgeTestTorrent(t, "1", "Some Album", 30, []string{"tt0000001"}, true, purgeTestFile{path: "/a.flac", size: 20, sid: "tt0000001"}, nfo),
		"video file title":  insertPurgeTestTorrent(t, "6", "Movie.2020.mkv", 10, nil, false, nfo),
		"no video, no info": insertPurgeTestTorrent(t, "2", "", 0, nil, false, nfo),
	}
	kept := map[string]string{
		"part of a pack":      insertPurgeTestTorrent(t, "5", "Big Pack", 100000, nil, false, nfo),
		"has a video":         insertPurgeTestTorrent(t, "3", "Movie", 1010, nil, false, video, nfo),
		"video, no match":     insertPurgeTestTorrent(t, "4", "Unknown", 1000, []string{"*"}, false, video),
		"no files, no match":  insertPurgeTestTorrent(t, "7", "Unknown", 1000, []string{"*"}, false),
		"no files, has match": insertPurgeTestTorrent(t, "8", "Movie", 1000, []string{"tt0000004"}, false),
	}

	stats, err := PurgeTorrents(PurgeOptions{NonVideo: true}, time.Time{}, nil)
	require.NoError(t, err)
	require.Equal(t, int64(3), stats.NoVideo)
	for name, hash := range removed {
		require.Zero(t, torrentRowCount(t, hash), name)
	}
	for name, hash := range kept {
		require.NotZero(t, torrentRowCount(t, hash), name)
	}

	// A second run finds nothing more.
	stats, err = PurgeTorrents(PurgeOptions{NonVideo: true}, time.Time{}, nil)
	require.NoError(t, err)
	require.Zero(t, stats.NoVideo)
}

func TestPurgeTorrentsBySizeAndMatch(t *testing.T) {
	setupTestDB(t)
	prevPause := purgePause
	purgePause = 0
	t.Cleanup(func() { purgePause = prevPause })
	prevURL := config.Integration.MatchLab.URL
	config.Integration.MatchLab.URL = "http://matchlab.test"
	t.Cleanup(func() { config.Integration.MatchLab.URL = prevURL })

	const big = 2 * PurgeMinSize
	nfo := purgeTestFile{path: "/Movie.nfo", size: 10, sid: "*"}
	tried := func(hash string) string {
		_, err := db.Exec("UPDATE torrent_info SET matchlab_retry_count = 1 WHERE hash = ?", hash)
		require.NoError(t, err)
		return hash
	}

	removed := map[string]string{
		"too small, has match": tried(insertPurgeTestTorrent(t, "1", "Sample", PurgeMinSize-1, []string{"tt0000001"}, false)),
		"no match":             tried(insertPurgeTestTorrent(t, "2", "Unknown", big, []string{"*"}, false, nfo)),
		"no match, no files":   tried(insertPurgeTestTorrent(t, "3", "Unknown", big, nil, false)),
	}
	kept := map[string]string{
		"imdb match":    tried(insertPurgeTestTorrent(t, "4", "Movie", big, []string{"tt0000004"}, false)),
		"anidb match":   tried(insertPurgeTestTorrent(t, "5", "Anime", big, nil, true)),
		"file sid":      tried(insertPurgeTestTorrent(t, "6", "Show", big, nil, false, purgeTestFile{path: "/S01E01.mkv", size: big, sid: "tt0000006:1:1"})),
		"file asid":     tried(insertPurgeTestTorrent(t, "7", "Anime", big, nil, false, purgeTestFile{path: "/01.mkv", size: big, sid: "*", asid: "42:1"})),
		"not tried yet": insertPurgeTestTorrent(t, "8", "New", big, nil, false),
		"unknown size":  insertPurgeTestTorrent(t, "9", "New", -1, nil, false),
	}

	stats, err := PurgeTorrents(PurgeOptions{TooSmall: true, NoMatch: true}, time.Time{}, nil)
	require.NoError(t, err)
	require.Equal(t, PurgeStats{Checked: 9, TooSmall: 1, NoMatch: 2}, stats)
	for name, hash := range removed {
		require.Zero(t, torrentRowCount(t, hash), name)
	}
	for name, hash := range kept {
		require.NotZero(t, torrentRowCount(t, hash), name)
	}

	// Filters that are off remove nothing.
	small := insertPurgeTestTorrent(t, "a", "Sample", 10, []string{"tt0000010"}, false)
	stats, err = PurgeTorrents(PurgeOptions{NoMatch: true}, time.Time{}, nil)
	require.NoError(t, err)
	require.Zero(t, stats.TooSmall+stats.NoMatch)
	require.NotZero(t, torrentRowCount(t, small))
}

func TestPurgeTorrentsNoMatchWithoutMatchLab(t *testing.T) {
	setupTestDB(t)
	prevPause := purgePause
	purgePause = 0
	t.Cleanup(func() { purgePause = prevPause })
	prevURL := config.Integration.MatchLab.URL
	config.Integration.MatchLab.URL = ""
	t.Cleanup(func() { config.Integration.MatchLab.URL = prevURL })

	const big = 2 * PurgeMinSize
	noMatch := insertPurgeTestTorrent(t, "1", "Unknown", big, []string{""}, false)
	matched := insertPurgeTestTorrent(t, "2", "Movie", big, []string{"tt0000002"}, false)
	notTried := insertPurgeTestTorrent(t, "3", "New", big, nil, false)

	stats, err := PurgeTorrents(PurgeOptions{NoMatch: true}, time.Time{}, nil)
	require.NoError(t, err)
	require.Equal(t, int64(1), stats.NoMatch)
	require.Zero(t, torrentRowCount(t, noMatch))
	require.NotZero(t, torrentRowCount(t, matched))
	require.NotZero(t, torrentRowCount(t, notTried))
}

func TestPurgeTorrentsNoMatchKeepsReleaseInfo(t *testing.T) {
	setupTestDB(t)
	prevPause := purgePause
	purgePause = 0
	t.Cleanup(func() { purgePause = prevPause })
	prevURL := config.Integration.MatchLab.URL
	config.Integration.MatchLab.URL = "http://matchlab.test"
	t.Cleanup(func() { config.Integration.MatchLab.URL = prevURL })

	const big = 2 * PurgeMinSize
	unmatched := func(digit, set string, args ...any) string {
		hash := insertPurgeTestTorrent(t, digit, "Unknown", big, []string{"*"}, false)
		_, err := db.Exec("UPDATE torrent_info SET matchlab_retry_count = 1"+set+" WHERE hash = ?", append(args, hash)...)
		require.NoError(t, err)
		return hash
	}

	removed := map[string]string{
		"no release info": unmatched("1", ""),
		"resolution only": unmatched("2", ", resolution = '1080p'"),
		"year only":       unmatched("3", ", year = ?", 2019),
	}
	kept := map[string]string{
		"quality":    unmatched("4", ", quality = 'WEB-DL'"),
		"season":     unmatched("5", ", seasons = '1'"),
		"episode":    unmatched("6", ", episodes = '3,4'"),
		"not parsed": unmatched("7", ", parsed_at = NULL"),
	}

	stats, err := PurgeTorrents(PurgeOptions{NoMatch: true}, time.Time{}, nil)
	require.NoError(t, err)
	require.Equal(t, PurgeStats{Checked: 7, NoMatch: 3}, stats)
	for name, hash := range removed {
		require.Zero(t, torrentRowCount(t, hash), name)
	}
	for name, hash := range kept {
		require.NotZero(t, torrentRowCount(t, hash), name)
	}

}

func TestPurgeTorrentsChangedSince(t *testing.T) {
	setupTestDB(t)
	prevPause := purgePause
	purgePause = 0
	t.Cleanup(func() { purgePause = prevPause })
	prevURL := config.Integration.MatchLab.URL
	config.Integration.MatchLab.URL = "http://matchlab.test"
	t.Cleanup(func() { config.Integration.MatchLab.URL = prevURL })

	const big = 2 * PurgeMinSize
	video := purgeTestFile{path: "/Movie.mkv", size: big, sid: "tt0000001"}
	matched := insertPurgeTestTorrent(t, "1", "Movie", big, []string{"tt0000001"}, false, video)
	pending := insertPurgeTestTorrent(t, "2", "New", big, nil, false)
	old := db.Timestamp{Time: time.Now().Add(-48 * time.Hour)}
	for _, q := range []string{
		"UPDATE torrent_info SET updated_at = ?, parsed_at = ?",
		"UPDATE torrent_stream SET uat = ?, uat = ?",
		"UPDATE imdb_torrent SET uat = ?, uat = ?",
	} {
		_, err := db.Exec(q, old, old)
		require.NoError(t, err)
	}
	all := PurgeOptions{NonVideo: true, TooSmall: true, NoMatch: true}
	since := time.Now().Add(-24 * time.Hour)

	stats, err := PurgeTorrents(all, since, nil)
	require.NoError(t, err)
	require.Equal(t, PurgeStats{}, stats)

	// The mapper gives up on the pending torrent; its updated_at moves.
	_, err = db.Exec("UPDATE torrent_info SET matchlab_retry_count = 1, updated_at = ? WHERE hash = ?", db.Timestamp{Time: time.Now()}, pending)
	require.NoError(t, err)
	// A new torrent without a video.
	noVideo := insertPurgeTestTorrent(t, "3", "Album", big, nil, false, purgeTestFile{path: "/a.flac", size: big})

	stats, err = PurgeTorrents(all, since, nil)
	require.NoError(t, err)
	require.Equal(t, int64(1), stats.NoMatch)
	require.Equal(t, int64(1), stats.NoVideo)
	require.Zero(t, torrentRowCount(t, pending))
	require.Zero(t, torrentRowCount(t, noVideo))
	require.NotZero(t, torrentRowCount(t, matched))

	// A full run checks the unchanged torrent too.
	stats, err = PurgeTorrents(all, time.Time{}, nil)
	require.NoError(t, err)
	require.Equal(t, PurgeStats{Checked: 2}, stats) // once in each table
}

func TestChangedScanPagesThroughEqualTimestamps(t *testing.T) {
	setupTestDB(t)
	prevSize := purgeBatchSize
	purgeBatchSize = 2
	t.Cleanup(func() { purgeBatchSize = prevSize })

	at := db.Timestamp{Time: time.Now()}
	want := []string{}
	for _, digit := range []string{"1", "2", "3", "4", "5"} {
		hash := insertPurgeTestTorrent(t, digit, "Pack", 100, nil, false,
			purgeTestFile{path: "/a.mkv", size: 1}, purgeTestFile{path: "/b.mkv", size: 1}, purgeTestFile{path: "/c.mkv", size: 1})
		want = append(want, hash)
	}
	_, err := db.Exec("UPDATE torrent_stream SET uat = ?", at)
	require.NoError(t, err)

	next := changedScan("torrent_stream", "uat", "h", time.Now().Add(-time.Minute))
	got := []string{}
	for done := false; !done; {
		var hashes []string
		hashes, done, err = next()
		require.NoError(t, err)
		for _, hash := range hashes {
			if !slices.Contains(got, hash) {
				got = append(got, hash)
			}
		}
	}
	require.Equal(t, want, got)
}
