package torrent_info

import (
	"strings"
	"testing"

	"github.com/MunifTanjim/stremthru/internal/db"
	ts "github.com/MunifTanjim/stremthru/internal/torrent_stream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type upsertRow struct {
	hash, title       string
	size              int64
	indexer, source   string
	category          string
	seeders, leechers int
	private           bool
}

// execUpsert runs the upsert query directly, bypassing prevRecordCache, and
// returns the number of rows SQLite inserted or updated.
func execUpsert(t *testing.T, r upsertRow) int64 {
	t.Helper()
	res, err := db.Exec(get_upsert_query(1), r.hash, r.title, r.size, r.indexer, r.source, r.category, r.seeders, r.leechers, r.private)
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	return n
}

func TestUpsertSkipsWriteWhenNothingChanged(t *testing.T) {
	// dht hits the dht condition. The others hit more_reliable (old source
	// not in dht/tio/ad/dl/rd). tio and rd hit neither and must stay no-op.
	for _, source := range []string{"dht", "ixr", "pm", "dmm", "mfn", "tio", "rd"} {
		t.Run(source, func(t *testing.T) {
			setupTestDB(t)
			row := upsertRow{
				hash:     strings.Repeat("a", 40),
				title:    "Some Movie 2024 1080p",
				size:     1234,
				source:   source,
				category: "movie",
				seeders:  10,
				leechers: 2,
			}

			require.EqualValues(t, 1, execUpsert(t, row), "initial insert")
			assert.EqualValues(t, 0, execUpsert(t, row), "same input must not rewrite the row")
		})
	}
}

func queryTorrentInfo(t *testing.T, hash string) upsertRow {
	t.Helper()
	r := upsertRow{hash: hash}
	require.NoError(t, db.QueryRow(
		"SELECT t_title, size, indexer, src, category, seeders, leechers, private FROM torrent_info WHERE hash = ?", hash,
	).Scan(&r.title, &r.size, &r.indexer, &r.source, &r.category, &r.seeders, &r.leechers, &r.private))
	return r
}

func TestUpsertDHTWritesWhenInfoChanged(t *testing.T) {
	setupTestDB(t)

	row := upsertRow{
		hash:     strings.Repeat("b", 40),
		title:    "Some Movie 2024 1080p",
		size:     1234,
		source:   "dht",
		seeders:  10,
		leechers: 2,
	}
	require.EqualValues(t, 1, execUpsert(t, row))

	row.title = "Some.Movie.2024.1080p.WEB"
	assert.EqualValues(t, 1, execUpsert(t, row), "title change")

	row.size = 5678
	assert.EqualValues(t, 1, execUpsert(t, row), "size change")

	row.seeders = 20
	assert.EqualValues(t, 1, execUpsert(t, row), "seeders change")

	row.leechers = 5
	assert.EqualValues(t, 1, execUpsert(t, row), "leechers change")

	assert.Equal(t, row, queryTorrentInfo(t, row.hash))
}

func TestUpsertMoreReliableWritesWhenInfoChanged(t *testing.T) {
	setupTestDB(t)

	row := upsertRow{
		hash:   strings.Repeat("c", 40),
		title:  "Some Movie 2024 1080p",
		size:   1234,
		source: "ixr",
	}
	require.EqualValues(t, 1, execUpsert(t, row))

	row.title = "Some.Movie.2024.1080p.WEB"
	assert.EqualValues(t, 0, execUpsert(t, row), "weak source must not replace its own title")
	assert.Equal(t, "Some Movie 2024 1080p", queryTorrentInfo(t, row.hash).title)

	row.source = "tio"
	assert.EqualValues(t, 1, execUpsert(t, row), "source change ixr -> tio")
	assert.Equal(t, "tio", queryTorrentInfo(t, row.hash).source)

	row.source = "ixr"
	row.title = "Other Title"
	assert.EqualValues(t, 0, execUpsert(t, row), "tio must not be replaced by ixr")
	assert.Equal(t, "Some.Movie.2024.1080p.WEB", queryTorrentInfo(t, row.hash).title)
}

func TestUpsertDHTReplacesOtherSource(t *testing.T) {
	setupTestDB(t)

	row := upsertRow{
		hash:   strings.Repeat("d", 40),
		title:  "Some Movie 2024 1080p",
		size:   1234,
		source: "tio",
	}
	require.EqualValues(t, 1, execUpsert(t, row))

	row.source = "dht"
	assert.EqualValues(t, 1, execUpsert(t, row), "source change tio -> dht")
	assert.Equal(t, "dht", queryTorrentInfo(t, row.hash).source)
}

func TestUpsertWeakSourceDoesNotReplaceWeakSource(t *testing.T) {
	for _, pair := range [][2]string{{"ixr", "pm"}, {"pm", "tb"}, {"dmm", "ixr"}, {"tb", "ato"}} {
		t.Run(pair[0]+"->"+pair[1], func(t *testing.T) {
			setupTestDB(t)
			row := upsertRow{hash: strings.Repeat("e", 40), title: "Title A", size: 1234, source: pair[0]}
			require.EqualValues(t, 1, execUpsert(t, row))

			row.source = pair[1]
			row.title = "Title B"
			assert.EqualValues(t, 0, execUpsert(t, row))
			got := queryTorrentInfo(t, row.hash)
			assert.Equal(t, pair[0], got.source)
			assert.Equal(t, "Title A", got.title)
		})
	}
}

func TestUpsertAnySourceReplacesLowestSource(t *testing.T) {
	for _, pair := range [][2]string{{"", "ixr"}, {"ato", "pm"}, {"mfn", "dmm"}, {"mfn", "tio"}} {
		t.Run(pair[0]+"->"+pair[1], func(t *testing.T) {
			setupTestDB(t)
			row := upsertRow{hash: strings.Repeat("f", 40), title: "Title A", size: 1234, source: pair[0]}
			require.EqualValues(t, 1, execUpsert(t, row))

			row.source = pair[1]
			row.title = "Title B"
			assert.EqualValues(t, 1, execUpsert(t, row))
			got := queryTorrentInfo(t, row.hash)
			assert.Equal(t, pair[1], got.source)
			assert.Equal(t, "Title B", got.title)
		})
	}
}

func TestUpsertIgnoresMediaFusion(t *testing.T) {
	setupTestDB(t)

	hash := strings.Repeat("9", 40)
	require.NoError(t, Upsert([]TorrentInfoInsertData{{
		Hash:         hash,
		TorrentTitle: "Some Movie 2024 1080p",
		Size:         1234,
		Source:       TorrentInfoSourceMediaFusion,
		Files:        ts.Files{{Idx: 0, Path: "/Some.Movie.2024.1080p.mkv", Name: "Some.Movie.2024.1080p.mkv", Size: 1234}},
	}}, TorrentInfoCategoryMovie, true))

	var count int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM torrent_info WHERE hash = ?", hash).Scan(&count))
	assert.Equal(t, 0, count, "torrent_info row")
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM torrent_stream WHERE h = ?", hash).Scan(&count))
	assert.Equal(t, 0, count, "torrent_stream rows")
}

func TestUpsertIndexerIsSetOnce(t *testing.T) {
	for _, tc := range []struct {
		name, from, to string
		wantWrite      bool
		wantIndexer    string
	}{
		{"sets missing", "", "A", true, "A"},
		{"replaces bitmagnet", "bitmagnet", "A", true, "A"},
		{"keeps existing", "A", "B", false, "A"},
		{"ignores bitmagnet", "A", "bitmagnet", false, "A"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupTestDB(t)
			row := upsertRow{hash: strings.Repeat("8", 40), title: "Title A", size: 1234, indexer: tc.from, source: "ixr", seeders: 10}
			require.EqualValues(t, 1, execUpsert(t, row))

			row.indexer = tc.to
			want := int64(0)
			if tc.wantWrite {
				want = 1
			}
			assert.Equal(t, want, execUpsert(t, row))
			assert.Equal(t, tc.wantIndexer, queryTorrentInfo(t, row.hash).indexer)
		})
	}
}
