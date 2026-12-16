package worker

import (
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"sync"
	"testing"

	"github.com/MunifTanjim/stremthru/internal/config"
	"github.com/MunifTanjim/stremthru/internal/db"
	"github.com/MunifTanjim/stremthru/internal/matchlab"
	"github.com/MunifTanjim/stremthru/internal/torrent_info"
	"github.com/MunifTanjim/stremthru/internal/torrent_stream"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

// Runs against a real PostgreSQL only when STREMTHRU_TEST_POSTGRES_URI is set;
// STREMTHRU_DATABASE_URI must name the same database, since queries are built
// for the dialect at package init. Concurrent torrent_stream.Record calls with
// the same files in different orders, alongside MatchLab mapping saves of the
// same torrents, must not fail with a deadlock.
func TestRecordAndMatchLabSaveDoNotDeadlock(t *testing.T) {
	uri := os.Getenv("STREMTHRU_TEST_POSTGRES_URI")
	if uri == "" || db.Dialect != db.DBDialectPostgres {
		t.Skip("STREMTHRU_TEST_POSTGRES_URI and a postgresql STREMTHRU_DATABASE_URI are not set")
	}
	sqlDB, err := sql.Open("pgx", uri)
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(16)
	goose.SetLogger(goose.NopLogger())
	require.NoError(t, goose.SetDialect("postgres"))
	require.NoError(t, goose.Up(sqlDB, "../../migrations/postgres"))
	db.SetForTesting(sqlDB, t.Cleanup)
	prevURL := config.Integration.MatchLab.URL
	config.Integration.MatchLab.URL = "http://matchlab.test"
	t.Cleanup(func() { config.Integration.MatchLab.URL = prevURL })

	const torrents, files = 30, 3
	hashes := make([]string, torrents)
	for i := range hashes {
		hashes[i] = fmt.Sprintf("d1%038x", i)
		_, err := sqlDB.Exec("INSERT INTO torrent_info (hash, t_title, parser_input, parser_version, src) VALUES ($1, $2, $2, $3, 'dht') ON CONFLICT DO NOTHING",
			hashes[i], "Title "+hashes[i], matchlab.ParserVersion)
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		sqlDB.Exec("DELETE FROM torrent_stream WHERE h LIKE 'd1%'")
		sqlDB.Exec("DELETE FROM imdb_torrent WHERE hash LIKE 'd1%'")
		sqlDB.Exec("DELETE FROM torrent_info WHERE hash LIKE 'd1%'")
	})
	path := func(f int) string { return fmt.Sprintf("/f%d.mkv", f) }
	items := func(size int64) []torrent_stream.InsertData {
		out := []torrent_stream.InsertData{}
		for _, hash := range hashes {
			for f := range files {
				out = append(out, torrent_stream.InsertData{Hash: hash, File: torrent_stream.File{Path: path(f), Idx: f, Size: size, Source: "tio"}})
			}
		}
		return out
	}

	var mu sync.Mutex
	var deadlocks, other []error
	collect := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "40P01" {
			deadlocks = append(deadlocks, err)
		} else {
			other = append(other, err)
		}
	}

	var wg sync.WaitGroup
	for w := range 4 {
		wg.Go(func() {
			for i := range 15 {
				batch := items(int64(1000 + w*100 + i))
				if w%2 == 1 {
					slices.Reverse(batch)
				} else {
					rand.Shuffle(len(batch), func(a, b int) { batch[a], batch[b] = batch[b], batch[a] })
				}
				// Bypass the in-memory write cache, so every call writes.
				torrent_stream.ForgetRecordsForTesting(batch)
				collect(torrent_stream.Record(batch, false))
			}
		})
	}
	for range 2 {
		wg.Go(func() {
			for range 15 {
				for _, i := range rand.Perm(torrents) {
					var revision int64
					if err := db.QueryRow("SELECT matchlab_file_revision FROM torrent_info WHERE hash = ?", hashes[i]).Scan(&revision); err != nil {
						collect(err)
						continue
					}
					mapping := matchLabMapping{IMDbIDs: []string{"tt0000001"}}
					for _, f := range rand.Perm(files) {
						mapping.Files = append(mapping.Files, matchLabFileResult{Path: path(f)})
					}
					ti := torrent_info.TorrentInfo{Hash: hashes[i], TorrentTitle: "Title " + hashes[i]}
					collect(saveMatchLabMapping(ti, mapping, revision))
				}
			}
		})
	}
	wg.Wait()
	require.Empty(t, other)
	require.Empty(t, deadlocks, "deadlocks: %d", len(deadlocks))
}
