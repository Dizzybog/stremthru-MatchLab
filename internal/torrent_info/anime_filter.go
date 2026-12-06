package torrent_info

import (
	"slices"

	"github.com/MunifTanjim/stremthru/internal/db"
	ts "github.com/MunifTanjim/stremthru/internal/torrent_stream"
)

// GetUnplayableAnimeHashes returns the torrents among hashes that an anime
// episode request should hide when no file is mapped to the episode: MatchLab
// has finished mapping them and they hold more than one video file. A torrent
// still awaiting mapping stays visible, and so does a single-video torrent,
// whose only video is played.
func GetUnplayableAnimeHashes(hashes []string) (map[string]bool, error) {
	result := map[string]bool{}
	for chunk := range slices.Chunk(hashes, 400) {
		cond, args := db.InStringValues(chunk)
		rows, err := db.Query(
			"SELECT s.h, s.p FROM "+ts.TableName+" s JOIN "+TableName+" t ON t.hash = s.h"+
				" WHERE s.h "+cond+" AND t.matchlab_mapped_at IS NOT NULL", args...,
		)
		if err != nil {
			return nil, err
		}
		videos := map[string]int{}
		for rows.Next() {
			var file ts.File
			var hash string
			if err := rows.Scan(&hash, &file.Path); err != nil {
				rows.Close()
				return nil, err
			}
			file.Normalize()
			if file.IsVideo() {
				videos[hash]++
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		for hash, count := range videos {
			if count > 1 {
				result[hash] = true
			}
		}
	}
	return result, nil
}
