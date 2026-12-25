package torrent_stream

import (
	"database/sql"
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"

	"github.com/MunifTanjim/stremthru/internal/db"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

// Runs against a real PostgreSQL only when STREMTHRU_TEST_POSTGRES_URI is set;
// STREMTHRU_DATABASE_URI must name the same database, since queries are built
// for the dialect at package init. Concurrent Record calls with the same files
// in opposite orders must not fail with a deadlock.
func TestConcurrentRecordsDoNotDeadlock(t *testing.T) {
	uri := os.Getenv("STREMTHRU_TEST_POSTGRES_URI")
	if uri == "" || db.Dialect != db.DBDialectPostgres {
		t.Skip("STREMTHRU_TEST_POSTGRES_URI and a postgresql STREMTHRU_DATABASE_URI are not set")
	}
	sqlDB, err := sql.Open("pgx", uri)
	require.NoError(t, err)
	goose.SetLogger(goose.NopLogger())
	require.NoError(t, goose.SetDialect("postgres"))
	require.NoError(t, goose.Up(sqlDB, "../../migrations/postgres"))
	db.SetForTesting(sqlDB, t.Cleanup)
	t.Cleanup(func() { sqlDB.Exec("DELETE FROM torrent_stream WHERE h LIKE 'd1%'") })

	deadlocks := func() (n int) {
		require.NoError(t, sqlDB.QueryRow("SELECT pg_stat_get_db_deadlocks(oid) FROM pg_database WHERE datname = current_database()").Scan(&n))
		return n
	}
	before := deadlocks()

	var wg sync.WaitGroup
	errs := make([]error, 4*20)
	for w := range 4 {
		wg.Go(func() {
			for i := range 20 {
				items := []InsertData{}
				for h := range 140 {
					// A new size on every call, so that every call writes.
					items = append(items, InsertData{Hash: fmt.Sprintf("d1%038x", h), File: File{Path: "/f.mkv", Size: int64(1000 + w*100 + i), Source: "tio"}})
				}
				if w%2 == 1 {
					slices.Reverse(items)
				}
				errs[w*20+i] = Record(items, true)
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	require.Equal(t, before, deadlocks(), "rows are locked in one order, so no deadlock happens at all")
}
