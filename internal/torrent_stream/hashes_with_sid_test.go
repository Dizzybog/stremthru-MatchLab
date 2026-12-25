package torrent_stream

import (
	"database/sql"
	"testing"

	"github.com/MunifTanjim/stremthru/internal/db"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

// A torrent counts for a SID when one of its files has that SID or the "*"
// wildcard; the wildcard check only runs for torrents not found by SID.
func TestGetHashesWithSIdFindsSIdAndWildcard(t *testing.T) {
	sqlDB, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	goose.SetLogger(goose.NopLogger())
	require.NoError(t, goose.SetDialect("sqlite"))
	require.NoError(t, goose.Up(sqlDB, "../../migrations/sqlite"))
	db.SetForTesting(sqlDB, t.Cleanup)

	episode := "1111111111111111111111111111111111111111"
	wildcard := "2222222222222222222222222222222222222222"
	other := "3333333333333333333333333333333333333333"
	for _, f := range []struct{ hash, path, sid string }{
		{episode, "/S05E05.mkv", "tt0096697:5:5"},
		{episode, "/S05E06.mkv", "tt0096697:5:6"},
		{wildcard, "/Extras.mkv", "*"},
		{other, "/S05E06.mkv", "tt0096697:5:6"},
	} {
		_, err := db.Exec("INSERT INTO torrent_stream (h, p, i, s, sid, asid, src, vhash) VALUES (?, ?, 0, 1, ?, '', 'tb', '')", f.hash, f.path, f.sid)
		require.NoError(t, err)
	}

	got, err := GetHashesWithSId([]string{episode, wildcard, other}, "tt0096697:5:5")
	require.NoError(t, err)
	require.Equal(t, map[string]bool{episode: true, wildcard: true}, got)

	got, err = GetHashesWithSId(nil, "tt0096697:5:5")
	require.NoError(t, err)
	require.Empty(t, got)
}
