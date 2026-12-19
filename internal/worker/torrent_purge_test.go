package worker

import (
	"database/sql"
	"testing"
	"time"

	"github.com/MunifTanjim/stremthru/internal/db"
	"github.com/MunifTanjim/stremthru/internal/torrent_info"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

func TestTorrentPurgeUsesSavedOptions(t *testing.T) {
	sqlDB, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	goose.SetLogger(goose.NopLogger())
	require.NoError(t, goose.SetDialect("sqlite"))
	require.NoError(t, goose.Up(sqlDB, "../../migrations/sqlite"))
	db.SetForTesting(sqlDB, t.Cleanup)

	insert := func(hash string, size int64, tid string) {
		_, err := db.Exec("INSERT INTO torrent_info (hash, t_title, size, src, matchlab_retry_count, parsed_at) VALUES (?, 'x', ?, 'dht', 1, ?)", hash, size, db.Timestamp{Time: time.Now()})
		require.NoError(t, err)
		if tid != "" {
			_, err = db.Exec("INSERT INTO imdb_torrent (hash, tid) VALUES (?, ?)", hash, tid)
			require.NoError(t, err)
		}
	}
	insert("1111111111111111111111111111111111111111", 1000, "tt0000001")
	insert("2222222222222222222222222222222222222222", 100<<20, "*")
	insert("3333333333333333333333333333333333333333", 100<<20, "tt0000003")

	opts, err := GetTorrentPurgeOptions()
	require.NoError(t, err)
	require.Equal(t, torrent_info.PurgeOptions{NonVideo: true}, opts)

	want := torrent_info.PurgeOptions{TooSmall: true, NoMatch: true}
	require.NoError(t, SetTorrentPurgeOptions(want))
	_, err = StartTorrentPurge("manual")
	require.NoError(t, err)

	var status TorrentPurgeStatus
	require.Eventually(t, func() bool {
		status, err = GetTorrentPurgeStatus()
		require.NoError(t, err)
		return status.Status != "started"
	}, 10*time.Second, 20*time.Millisecond)
	require.Equal(t, "done", status.Status, status.Error)
	require.Equal(t, want, status.Options)
	require.Equal(t, int64(1), status.TooSmall)
	require.Equal(t, int64(1), status.NoMatch)

	// A daily run after it checks only what changed since that run started.
	// Runs in the same second tie in the job log, so read what Start returns.
	run := func(trigger string) TorrentPurgeStatus {
		t.Helper()
		status, err := StartTorrentPurge(trigger)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			torrentPurgeState.Lock()
			defer torrentPurgeState.Unlock()
			return !torrentPurgeState.active
		}, 10*time.Second, 20*time.Millisecond)
		return status
	}
	daily := run("daily")
	require.WithinDuration(t, time.Now().Add(-torrentPurgeCursorOverlap), daily.Since, time.Minute)

	// Other filters make the next daily run check everything again.
	require.NoError(t, SetTorrentPurgeOptions(torrent_info.PurgeOptions{NonVideo: true}))
	require.True(t, run("daily").Since.IsZero())
}
