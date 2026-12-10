package torrent_info

import (
	"strings"
	"testing"

	"github.com/MunifTanjim/stremthru/internal/db"
	ts "github.com/MunifTanjim/stremthru/internal/torrent_stream"
	"github.com/stretchr/testify/require"
)

func TestListUnlistedPackHashesByStremId(t *testing.T) {
	setupTestDB(t)

	add := func(char, seasons, episodes string, files ts.Files) string {
		// Unique hashes: Upsert skips rows it remembers writing in other tests.
		hash := "0ac7" + strings.Repeat(char, 36)
		require.NoError(t, Upsert([]TorrentInfoInsertData{{
			Hash:         hash,
			TorrentTitle: "Example Show " + char,
			Size:         1024,
			Category:     TorrentInfoCategorySeries,
			Source:       TorrentInfoSourceTorrentio,
			Files:        files,
		}}, TorrentInfoCategorySeries, true))
		_, err := db.Exec("UPDATE torrent_info SET seasons = ?, episodes = ? WHERE hash = ?", seasons, episodes, hash)
		require.NoError(t, err)
		_, err = db.Exec("INSERT INTO imdb_torrent (hash, tid) VALUES (?, ?)", hash, "tt1234567")
		require.NoError(t, err)
		return hash
	}

	cache := func(store, hash string, isCached bool) {
		_, err := db.Exec("INSERT INTO magnet_cache (store, hash, is_cached) VALUES (?, ?, ?)", store, hash, isCached)
		require.NoError(t, err)
	}
	dhtFiles := ts.Files{{Idx: 0, Path: "/Example.Show.S02E01.mkv", Size: 512, Source: "dht"}}

	seasonPack := add("a", "2", "", nil)
	unknownSeason := add("b", "", "", nil)
	unknownSeasonWithEpisodes := add("c", "", "5", nil)
	add("d", "1", "", nil)  // other season
	add("e", "2", "5", nil) // episode known: the fast lookup handles it
	// DHT stores only a few files of a pack: still unlisted.
	partialDHT := add("f", "2", "", dhtFiles)
	listed := add("7", "2", "", dhtFiles)
	cache("tb", listed, true)
	uncachedAtStore := add("8", "2", "", nil)
	cache("tb", uncachedAtStore, false)
	cachedAtOtherStore := add("9", "2", "", nil)
	cache("rd", cachedAtOtherStore, true)

	hashes, err := ListUnlistedPackHashesByStremId("tt1234567:2:5", []string{"tb"})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{seasonPack, unknownSeason, unknownSeasonWithEpisodes, partialDHT, uncachedAtStore, cachedAtOtherStore}, hashes)

	for _, id := range []string{"tt1234567", "tt1234567:2", "kitsu:1:5"} {
		hashes, err := ListUnlistedPackHashesByStremId(id, []string{"tb"})
		if err == nil {
			require.Empty(t, hashes, id)
		}
	}
}
