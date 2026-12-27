package torrent_info

import (
	"slices"
	"strings"
	"testing"

	"github.com/MunifTanjim/stremthru/internal/db"
	ts "github.com/MunifTanjim/stremthru/internal/torrent_stream"
	"github.com/stretchr/testify/require"
)

// Black Clover: AniDB has the second season as its own work, without an IMDb
// id. IMDb calls old episode 60 S02E09, which is not episode 9 of that work.
func TestKitsuIdAlsoFindsFilesByIMDbId(t *testing.T) {
	setupTestDB(t)

	exec := func(query string, args ...any) {
		t.Helper()
		_, err := db.Exec(query, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO anime_id_map (type, anidb, kitsu, mal, imdb) VALUES
		('TV', '12665', '13209', '34572', 'tt7441658'),
		('TV', '19433', '50024', '61967', NULL),
		('MOVIE', NULL, '44242', '48585', 'tt22868844'),
		('TV', '501', '601', NULL, 'tt0000501'),
		('TV', '502', '602', NULL, 'tt0000502'),
		('TV', '503', '603', NULL, NULL)`)
	exec(`INSERT INTO anidb_tvdb_episode_map (anidb_id, tvdb_id, anidb_season, tvdb_season, start, "end", "offset", before, map) VALUES
		('12665', '331753', 1, 1, 0, 0, 0, '', ''),
		('19433', '331753', 1, 2, 0, 0, 0, '', ''),
		('501', '900', 1, 1, 0, 0, 0, '', ''),
		('502', '900', 1, 2, 0, 0, 0, '', ''),
		('503', '900', 1, 3, 0, 0, 0, '', '')`)

	hash := func(c string) string { return strings.Repeat(c, 40) }
	for _, f := range [][4]string{
		{"a", "Black.Clover.S02E09.mkv", "tt7441658:2:9", ""},
		{"b", "Black.Clover.S01E60.mkv", "tt7441658:2:9", "12665:60"},
		{"c", "Black.Clover.2nd.Season.09.mkv", "tt7441658:2:9", "19433:9"},
		{"d", "Black.Clover.Movie.mkv", "tt22868844", ""},
	} {
		exec("INSERT INTO torrent_stream (h, p, i, s, sid, asid, src) VALUES (?, ?, 3, 100, ?, ?, 'tio')",
			hash(f[0]), "/"+f[1], f[2], f[3])
	}

	for sid, want := range map[string][]string{
		"kitsu:50024:9":  {hash("a"), hash("c")},
		"mal:61967:9":    {hash("a"), hash("c")},
		"kitsu:50024:10": {},
		"kitsu:13209:60": {hash("b")},
		"kitsu:44242":    {hash("d")},
	} {
		hashes, err := ListHashesByStremIdFast(sid)
		require.NoError(t, err)
		require.ElementsMatch(t, want, hashes, sid)
		for _, h := range []string{hash("a"), hash("b"), hash("c"), hash("d")} {
			file, err := ts.GetFile(h, sid)
			require.NoError(t, err)
			require.Equal(t, slices.Contains(want, h), file != nil, "%s %s", sid, h)
		}
	}

	nsid, err := ts.NormalizeStreamId("kitsu:50024:9")
	require.NoError(t, err)
	require.Equal(t, "19433", nsid.Id)
	matched, err := ts.GetMatchingFilesByHashes([]string{hash("a"), hash("b"), hash("c")}, nsid.Id+":"+nsid.Episode, nsid.IMDBSId)
	require.NoError(t, err)
	require.Len(t, matched, 2)
	require.NotContains(t, matched, hash("b"))
	byHash, err := ts.GetFilesByHashes([]string{hash("a"), hash("b")})
	require.NoError(t, err)
	require.NotNil(t, nsid.AnimeVideo(byHash[hash("a")]))
	require.Nil(t, nsid.AnimeVideo(byHash[hash("b")]))

	// The other seasons disagree on the IMDb id: do not guess.
	nsid, err = ts.NormalizeStreamId("kitsu:603:1")
	require.NoError(t, err)
	require.Empty(t, nsid.IMDBSId)
}
