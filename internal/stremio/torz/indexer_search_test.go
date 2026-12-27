package stremio_torz

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MunifTanjim/stremthru/internal/db"
	"github.com/MunifTanjim/stremthru/internal/logger"
	"github.com/MunifTanjim/stremthru/internal/matchlab"
	tznc "github.com/MunifTanjim/stremthru/internal/torznab/client"
	"github.com/MunifTanjim/stremthru/internal/torznab/generic"
	"github.com/MunifTanjim/stremthru/internal/util"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

// newTextIndexer only takes text, and returns every release for every query.
func newTextIndexer(t *testing.T, releases ...string) (indexer tznc.Indexer, queries func() []string) {
	var mu sync.Mutex
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		if r.URL.Query().Get("t") == "caps" {
			io.WriteString(w, `<caps><server title="text"/><searching><search available="yes" supportedParams="q"/></searching></caps>`)
			return
		}
		mu.Lock()
		seen = append(seen, r.URL.Query().Get("q"))
		mu.Unlock()
		io.WriteString(w, `<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel>`)
		for i, title := range releases {
			hash := fmt.Sprintf("%040d", i+1)
			fmt.Fprintf(w, `<item><title>%s</title><guid>%s</guid><enclosure length="1000" type="application/x-bittorrent"/>
				<torznab:attr name="infohash" value="%s"/><torznab:attr name="magneturl" value="magnet:?xt=urn:btih:%s"/></item>`,
				title, hash, hash, hash)
		}
		io.WriteString(w, `</channel></rss>`)
	}))
	t.Cleanup(server.Close)
	return generic.NewClient(&generic.TorznabClientConfig{BaseURL: server.URL, APIKey: "key", Name: "text"}), func() []string {
		mu.Lock()
		defer mu.Unlock()
		slices.Sort(seen)
		return seen
	}
}

func TestIndexerSearchChecksReleasesWithMatchLab(t *testing.T) {
	sqlDB, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	goose.SetLogger(goose.NopLogger())
	require.NoError(t, goose.SetDialect("sqlite"))
	require.NoError(t, goose.Up(sqlDB, "../../../migrations/sqlite"))
	db.SetForTesting(sqlDB, t.Cleanup)
	_, err = db.Exec(`INSERT INTO imdb_title (tid, title, orig_title, year, type, is_adult) VALUES
		('tt0388629', 'One Piece', '', 1999, 'tvSeries', false)`)
	require.NoError(t, err)

	const numbered, seasoned, other = "[Group] One Piece - 1089 (1080p)", "One.Piece.S22E04.1080p", "[Group] One Piece - 1090 (1080p)"
	sids := map[string]string{numbered: "tt0388629:22:4", other: "tt0388629:22:5"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct{ Title string }
		json.NewDecoder(r.Body).Decode(&input)
		switch r.URL.Path {
		case "/search/titles":
			io.WriteString(w, `{"imdb_id":"tt0388629","titles":["one piece"],"year":1999,"type":"series","season":22,"episode":4,
				"anime":[{"title":"one piece","episode":1089}]}`)
		case "/match":
			sid := "null"
			if s := sids[input.Title]; s != "" {
				sid = `"` + s + `"`
			}
			fmt.Fprintf(w, `{"sid_start":%s,"sid_end":%s,"asid_start":null,"asid_end":null}`, sid, sid)
		case "/parse":
			if strings.Contains(input.Title, "S22E04") {
				io.WriteString(w, `{"title":"One Piece","seasons":[22],"episodes":[4]}`)
			} else {
				io.WriteString(w, `{"title":"One Piece","episodes":[1089]}`)
			}
		}
	}))
	t.Cleanup(server.Close)
	client, err := matchlab.NewClient(server.URL, time.Second, 4)
	require.NoError(t, err)
	origDefault := matchlab.Default
	t.Cleanup(func() { matchlab.Default = origDefault })

	search := func() (queries, found []string) {
		indexer, seen := newTextIndexer(t, numbered, seasoned, other)
		ctx := &Ctx{Indexers: []tznc.Indexer{indexer}}
		ctx.Log = logger.Scoped("test")
		streams, _, err := GetStreamsFromIndexers(context.Background(), ctx, "series", "tt0388629:22:4", func() {})
		require.NoError(t, err)
		for _, stream := range streams {
			if !slices.Contains(found, stream.R.TTitle) {
				found = append(found, stream.R.TTitle)
			}
		}
		return seen(), found
	}

	// The running number is searched and kept; the next episode is not. The
	// release MatchLab does not know is judged by its parsed title.
	matchlab.Default = client
	queries, found := search()
	require.Equal(t, []string{"one piece", "one piece 1089", "one piece S22", "one piece S22E04"}, queries)
	require.ElementsMatch(t, []string{numbered, seasoned}, found)

	// Without MatchLab the native parser still finds the plain release.
	server.Close()
	queries, found = search()
	require.Equal(t, []string{"One Piece", "One Piece S22", "One Piece S22E04"}, queries)
	require.Equal(t, []string{seasoned}, found)
}

// Black Clover: MatchLab does not link the second season (AniDB 19433) to IMDb,
// so releases of it have only an IMDb id. Old episode 60 is S02E09 on IMDb.
func TestIndexerSearchForKitsuAcceptsIMDbId(t *testing.T) {
	sqlDB, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	goose.SetLogger(goose.NopLogger())
	require.NoError(t, goose.SetDialect("sqlite"))
	require.NoError(t, goose.Up(sqlDB, "../../../migrations/sqlite"))
	db.SetForTesting(sqlDB, t.Cleanup)
	for _, query := range []string{
		`INSERT INTO anime_id_map (type, anidb, kitsu, imdb) VALUES ('TV', '12665', '13209', 'tt7441658'), ('TV', '19433', '50025', NULL)`,
		`INSERT INTO anidb_tvdb_episode_map (anidb_id, tvdb_id, anidb_season, tvdb_season, start, "end", "offset", before, map) VALUES
			('12665', '331753', 1, 1, 0, 0, 0, '', ''), ('19433', '331753', 1, 2, 0, 0, 0, '', '')`,
	} {
		_, err = db.Exec(query)
		require.NoError(t, err)
	}

	const season2, old, next = "Black.Clover.S02E09.1080p", "[Group] Black Clover - 60 (1080p)", "Black.Clover.S02E10.1080p"
	answers := map[string]string{
		season2: `{"sid_start":"tt7441658:2:9","sid_end":"tt7441658:2:9","asid_start":null,"asid_end":null}`,
		old:     `{"sid_start":"tt7441658:2:9","sid_end":"tt7441658:2:9","asid_start":"12665:60","asid_end":"12665:60"}`,
		next:    `{"sid_start":"tt7441658:2:10","sid_end":"tt7441658:2:10","asid_start":null,"asid_end":null}`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct{ Title string }
		json.NewDecoder(r.Body).Decode(&input)
		switch r.URL.Path {
		case "/search/titles":
			io.WriteString(w, `{"imdb_id":null,"titles":["black clover"],"type":"series","anime":[{"title":"black clover 2nd season","episode":9}]}`)
		case "/match":
			io.WriteString(w, answers[input.Title])
		case "/parse":
			io.WriteString(w, `{"title":"Black Clover"}`)
		}
	}))
	t.Cleanup(server.Close)
	client, err := matchlab.NewClient(server.URL, time.Second, 4)
	require.NoError(t, err)
	origDefault := matchlab.Default
	t.Cleanup(func() { matchlab.Default = origDefault })
	matchlab.Default = client

	indexer, _ := newTextIndexer(t, season2, old, next)
	ctx := &Ctx{Indexers: []tznc.Indexer{indexer}}
	ctx.Log = logger.Scoped("test")
	streams, _, err := GetStreamsFromIndexers(context.Background(), ctx, "series", "kitsu:50025:9", func() {})
	require.NoError(t, err)
	found := []string{}
	for _, stream := range streams {
		if !slices.Contains(found, stream.R.TTitle) {
			found = append(found, stream.R.TTitle)
		}
	}
	require.Equal(t, []string{season2}, found)
}

func TestMatchesTitle(t *testing.T) {
	strn := util.NewStringNormalizer()
	require.True(t, matchesTitle([]string{"기생충"}, "기생충", strn))
	require.True(t, matchesTitle([]string{"parasite"}, "Parasites", strn))
	require.False(t, matchesTitle([]string{"기생충"}, "Dune", strn))
}
