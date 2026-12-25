package torrent_info

import (
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MunifTanjim/stremthru/internal/db"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

// Runs against an empty PostgreSQL only when STREMTHRU_TEST_POSTGRES_URI is
// set: SQLite has no row locks. A row locked by another writer is skipped and
// taken by a later pass, instead of being waited for.
func TestResetAllMatchLabMappingsSkipsLockedRows(t *testing.T) {
	uri := os.Getenv("STREMTHRU_TEST_POSTGRES_URI")
	if uri == "" {
		t.Skip("STREMTHRU_TEST_POSTGRES_URI is not set")
	}
	sqlDB, err := sql.Open("pgx", uri)
	require.NoError(t, err)
	goose.SetLogger(goose.NopLogger())
	require.NoError(t, goose.SetDialect("postgres"))
	require.NoError(t, goose.Up(sqlDB, "../../migrations/postgres"))
	prevDialect, prevTimestamp := db.Dialect, db.CurrentTimestamp
	db.Dialect, db.CurrentTimestamp = db.DBDialectPostgres, "CURRENT_TIMESTAMP"
	t.Cleanup(func() { db.Dialect, db.CurrentTimestamp = prevDialect, prevTimestamp })
	db.SetForTesting(sqlDB, t.Cleanup)

	hashes := []string{}
	for _, digit := range []string{"1", "2", "3"} {
		hash := strings.Repeat(digit, 40)
		hashes = append(hashes, hash)
		_, err := sqlDB.Exec("INSERT INTO torrent_info (hash, t_title, src, matchlab_mapped_at) VALUES ($1, $1, 'dht', $2)",
			hash, time.Now().Add(-time.Hour))
		require.NoError(t, err)
	}

	writer, err := sqlDB.Begin()
	require.NoError(t, err)
	defer writer.Rollback()
	_, err = writer.Exec("UPDATE torrent_info SET seeders = 1 WHERE hash = $1", hashes[0])
	require.NoError(t, err)

	stats, err := resetAllMatchLabMappings(false, 1, func(s MatchLabResetStats) {
		if s.Torrents == 2 {
			require.NoError(t, writer.Commit())
		}
	})
	require.NoError(t, err)
	require.Equal(t, int64(3), stats.Torrents)

	var mapped int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM torrent_info WHERE matchlab_mapped_at IS NOT NULL").Scan(&mapped))
	require.Zero(t, mapped)
}
