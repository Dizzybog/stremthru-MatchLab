package worker

import (
	"database/sql"
	"testing"

	"github.com/MunifTanjim/stremthru/internal/db"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

func TestIsMultiEpisodeFile(t *testing.T) {
	for path, want := range map[string]bool{
		"/Knight.Rider.S01E01-E02.Knight.of.the.Phoenix.1080i.BluRay.mkv": true,
		"/Show.S01E01E02.720p.mkv":                                        true,
		"/Show.S01E01-02.720p.mkv":                                        true,
		"/Show S01E01 - E02.mkv":                                          true,
		"/Show.1x01-02.mkv":                                               true,
		"/Knight.Rider.S01E03.Deadly.Maneuvers.1080i.BluRay.mkv":          false,
		"/Show.S01E01-1080p.mkv":                                          false,
		"/Show.S01E01.mkv":                                                false,
		"/Show.S01E01-E02.nfo":                                            false,
	} {
		require.Equal(t, want, isMultiEpisodeFile(path), path)
	}
}

func TestMatchLabRangeBackfillRequeuesMappedTorrentsOnce(t *testing.T) {
	sqlDB, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	goose.SetLogger(goose.NopLogger())
	require.NoError(t, goose.SetDialect("sqlite"))
	require.NoError(t, goose.Up(sqlDB, "../../migrations/sqlite"))
	db.SetForTesting(sqlDB, t.Cleanup)
	prevPause := matchLabRangeBackfillPause
	matchLabRangeBackfillPause = 0
	t.Cleanup(func() { matchLabRangeBackfillPause = prevPause })

	insert := func(hash string, mapped bool, files map[string]string) {
		mappedAt := "NULL"
		if mapped {
			mappedAt = db.CurrentTimestamp
		}
		_, err := db.Exec("INSERT INTO torrent_info (hash, t_title, size, src, matchlab_mapped_at) VALUES (?, 'x', 1, 'dht', "+mappedAt+")", hash)
		require.NoError(t, err)
		i := 0
		for path, sid := range files {
			_, err := db.Exec("INSERT INTO torrent_stream (h, p, i, s, sid, src) VALUES (?, ?, ?, 1, ?, 'dht')", hash, path, i, sid)
			require.NoError(t, err)
			i++
		}
	}
	const (
		affected = "1111111111111111111111111111111111111111"
		fine     = "2222222222222222222222222222222222222222"
		pending  = "3333333333333333333333333333333333333333"
		mappedOK = "4444444444444444444444444444444444444444"
	)
	insert(affected, true, map[string]string{"/S01E01-E02.mkv": "*", "/S01E03.mkv": "tt0083437:1:3"})
	insert(fine, true, map[string]string{"/S01E01.mkv": "tt0083437:1:1"})
	insert(pending, false, map[string]string{"/S01E01-E02.mkv": "*"})
	insert(mappedOK, true, map[string]string{"/S01E01-E02.mkv": "tt0083437:1:1"})

	requeued, err := runMatchLabRangeBackfill()
	require.NoError(t, err)
	require.Equal(t, 1, requeued)
	mapped := func(hash string) bool {
		var n int
		require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM torrent_info WHERE hash = ? AND matchlab_mapped_at IS NOT NULL", hash).Scan(&n))
		return n == 1
	}
	require.False(t, mapped(affected))
	require.True(t, mapped(fine))
	require.True(t, mapped(mappedOK))

	// It runs once.
	_, err = db.Exec("UPDATE torrent_info SET matchlab_mapped_at = " + db.CurrentTimestamp)
	require.NoError(t, err)
	_, err = db.Exec("UPDATE torrent_stream SET sid = '*'")
	require.NoError(t, err)
	requeued, err = runMatchLabRangeBackfill()
	require.NoError(t, err)
	require.Zero(t, requeued)
}
