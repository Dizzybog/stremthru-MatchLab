package torrent_info

import (
	"strings"
	"testing"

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
	_, err := db.Exec("INSERT INTO torrent_info (hash, t_title, size, src) VALUES (?, ?, ?, 'dht')", hash, title, size)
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

func TestPurgeNonVideoTorrents(t *testing.T) {
	setupTestDB(t)
	prevPause := nonVideoPurgePause
	nonVideoPurgePause = 0
	t.Cleanup(func() { nonVideoPurgePause = prevPause })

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

	stats, err := PurgeNonVideoTorrents(nil)
	require.NoError(t, err)
	require.Equal(t, int64(3), stats.NoVideo)
	for name, hash := range removed {
		require.Zero(t, torrentRowCount(t, hash), name)
	}
	for name, hash := range kept {
		require.NotZero(t, torrentRowCount(t, hash), name)
	}

	// A second run finds nothing more.
	stats, err = PurgeNonVideoTorrents(nil)
	require.NoError(t, err)
	require.Zero(t, stats.NoVideo)
}
