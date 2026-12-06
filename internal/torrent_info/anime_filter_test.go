package torrent_info

import (
	"strings"
	"testing"

	"github.com/MunifTanjim/stremthru/internal/db"
	ts "github.com/MunifTanjim/stremthru/internal/torrent_stream"
	"github.com/stretchr/testify/require"
)

func TestGetUnplayableAnimeHashes(t *testing.T) {
	setupTestDB(t)

	insert := func(hash string, files ts.Files) {
		require.NoError(t, Upsert([]TorrentInfoInsertData{{
			Hash:         hash,
			TorrentTitle: "Example Anime Batch",
			Size:         1024,
			Category:     TorrentInfoCategorySeries,
			Source:       TorrentInfoSourceTorrentio,
			Files:        files,
		}}, TorrentInfoCategorySeries, true))
	}
	mapped := strings.Repeat("d", 40)
	single := strings.Repeat("e", 40)
	pending := strings.Repeat("f", 40)
	batch := ts.Files{
		{Idx: 0, Path: "/Example - 01.mkv", Size: 512},
		{Idx: 1, Path: "/Example - 02.mkv", Size: 512},
		{Idx: 2, Path: "/Example - 01.ass", Size: 1},
	}
	insert(mapped, batch)
	insert(single, ts.Files{{Idx: 0, Path: "/Example Movie.mkv", Size: 512}, {Idx: 1, Path: "/Example Movie.ass", Size: 1}})
	insert(pending, batch)
	_, err := db.Exec("UPDATE torrent_info SET matchlab_mapped_at = "+db.CurrentTimestamp+" WHERE hash IN (?, ?)", mapped, single)
	require.NoError(t, err)

	hidden, err := GetUnplayableAnimeHashes([]string{mapped, single, pending})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{mapped: true}, hidden)
}
