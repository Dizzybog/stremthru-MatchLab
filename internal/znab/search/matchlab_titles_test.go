package znabsearch

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/MunifTanjim/stremthru/internal/db"
	"github.com/MunifTanjim/stremthru/internal/logger"
	"github.com/MunifTanjim/stremthru/internal/matchlab"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

func TestQueriesUseMatchLabTitles(t *testing.T) {
	sqlDB, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	goose.SetLogger(goose.NopLogger())
	require.NoError(t, goose.SetDialect("sqlite"))
	require.NoError(t, goose.Up(sqlDB, "../../../migrations/sqlite"))
	db.SetForTesting(sqlDB, t.Cleanup)
	_, err = db.Exec(`INSERT INTO imdb_title (tid, title, orig_title, year, type, is_adult) VALUES
		('tt2560140', 'Attack on Titan: Local', '', 2013, 'tvSeries', false),
		('tt1160419', 'Dune: Part One', '', 0, 'movie', false)`)
	require.NoError(t, err)

	var status int
	var answer string
	var input map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		input = nil
		json.NewDecoder(r.Body).Decode(&input)
		w.WriteHeader(status)
		io.WriteString(w, answer)
	}))
	t.Cleanup(server.Close)
	client, err := matchlab.NewClient(server.URL, time.Second, 1)
	require.NoError(t, err)
	origDefault := matchlab.Default
	t.Cleanup(func() { matchlab.Default = origDefault })

	indexer := testIndexer(t)
	queries := func(sid string) []string {
		meta, nsid, err := GetQueryMeta(logger.Scoped("test"), sid)
		require.NoError(t, err)
		bySid, err := BuildQueriesForTorznab(indexer, QueryBuilderConfig{Meta: meta, NSId: nsid, SearchMode: "query"})
		require.NoError(t, err)
		found := []string{}
		for _, items := range bySid {
			for _, item := range items {
				found = append(found, item.Query.Get("q"))
			}
		}
		slices.Sort(found)
		return found
	}

	matchlab.Default, status = client, 200
	answer = `{"imdb_id":"tt2560140","titles":["shingeki no kyojin","attack on titan"],"year":2013,"type":"series","season":4,"episode":5,
		"anime":[{"title":"shingeki no kyojin the final season","episode":5},{"title":"shingeki no kyojin","episode":64}]}`
	require.Equal(t, []string{
		"attack on titan", "attack on titan S04", "attack on titan S04E05",
		"shingeki no kyojin", "shingeki no kyojin 64", "shingeki no kyojin S04", "shingeki no kyojin S04E05",
		"shingeki no kyojin the final season 05",
	}, queries("tt2560140:4:5"))
	require.Equal(t, map[string]any{"imdb_id": "tt2560140", "season": 4.0, "episode": 5.0}, input)

	// Results may still carry a title that is not searched for.
	meta, _, err := GetQueryMeta(logger.Scoped("test"), "tt2560140:4:5")
	require.NoError(t, err)
	require.Contains(t, meta.KnownTitles, "Attack on Titan: Local")

	// The AniDB id of the part gives the season of the series.
	require.Contains(t, queries("anidb:14977:5"), "attack on titan S04E05")
	require.Equal(t, map[string]any{"anidb_id": "14977", "episode": 5.0}, input)

	// Off, down, too old or an unknown id: the local titles.
	local := []string{"Attack on Titan: Local", "Attack on Titan: Local S04", "Attack on Titan: Local S04E05"}
	for name, tc := range map[string]struct {
		client *matchlab.Client
		status int
		answer string
	}{
		"off":     {nil, 200, answer},
		"old":     {client, 404, ""},
		"down":    {client, 503, `{"error":"indexing"}`},
		"unknown": {client, 200, `{"titles":[],"year":null,"type":null,"season":4,"episode":5,"anime":[]}`},
	} {
		matchlab.Default, status, answer = tc.client, tc.status, tc.answer
		require.Equal(t, local, queries("tt2560140:4:5"), name)
	}

	// A movie without a known year is searched by title.
	matchlab.Default = nil
	require.Equal(t, []string{"Dune: Part One"}, queries("tt1160419"))
}
