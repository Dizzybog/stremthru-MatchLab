package torrent_info

import (
	"slices"
	"strconv"
	"strings"

	"github.com/MunifTanjim/stremthru/internal/db"
	"github.com/MunifTanjim/stremthru/internal/imdb_torrent"
	ts "github.com/MunifTanjim/stremthru/internal/torrent_stream"
)

// ListHashesByStremIdFast returns only verified, pre-mapped episode/season
// streams. The expensive IMDb torrent_info season/episode fallback is left
// to background mapping instead of running on each live search.
// Non-scoped requests keep the original complete lookup semantics.
func ListHashesByStremIdFast(stremId string) ([]string, error) {
	nsid, err := ts.NormalizeStreamId(stremId)
	if err != nil {
		return nil, err
	}
	if nsid.IsAnime || !nsid.IsSeries() {
		return ListHashesByStremId(stremId)
	}

	query := "SELECT DISTINCT " + ts.Column.Hash + " FROM " + ts.TableName +
		" WHERE " + ts.Column.SId + " = ?"
	args := []any{stremId}
	if nsid.Episode == "" {
		query += " OR " + ts.Column.SId + " LIKE ?"
		args = append(args, stremId+":%")
	}

	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hashes := []string{}
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, err
		}
		hashes = append(hashes, hash)
	}
	return hashes, rows.Err()
}

// UnlistedPackHashesLimit bounds how many packs one stream request adds to
// its debrid cache check.
const UnlistedPackHashesLimit = 100

// ListUnlistedPackHashesByStremId returns torrents of an IMDb series that may
// hold the requested episode but whose full file list is not known: the
// season is unknown, or the season matches and the episode is unknown (season
// packs). The fast lookup cannot find them, because their files are not
// mapped to the episode.
//
// A file list counts as full once one of storeCodes has reported the torrent
// as cached: the cache check stores the whole file list. Rows in
// torrent_stream are not enough, since DHT and indexers often store only a
// few files of a pack. After the check, MatchLab maps the new files and the
// fast lookup finds the pack if it holds the episode.
func ListUnlistedPackHashesByStremId(stremId string, storeCodes []string) ([]string, error) {
	nsid, err := ts.NormalizeStreamId(stremId)
	if err != nil {
		return nil, err
	}
	if nsid.IsAnime || nsid.Season == "" || nsid.Episode == "" {
		// Anime lookups already include packs with an unknown season or episode.
		return []string{}, nil
	}
	query := "SELECT ito." + imdb_torrent.Column.Hash +
		" FROM " + imdb_torrent.TableName + " ito JOIN " + TableName + " ti ON ito." + imdb_torrent.Column.Hash + " = ti." + Column.Hash +
		" WHERE ito." + imdb_torrent.Column.TId + " = ?" +
		" AND (ti." + Column.Seasons + " = '' OR (CONCAT(',', ti." + Column.Seasons + ", ',') LIKE ? AND ti." + Column.Episodes + " = ''))" +
		" LIMIT " + strconv.Itoa(UnlistedPackHashesLimit)
	args := []any{nsid.Id, "%," + nsid.Season + ",%"}
	if len(storeCodes) > 0 {
		// store first: magnet_cache's primary key is (store, hash).
		in, storeArgs := db.InStringValues(storeCodes)
		query = strings.Replace(query, " LIMIT ", " AND NOT EXISTS (SELECT 1 FROM magnet_cache mc WHERE mc.store "+in+
			" AND mc.hash = ito."+imdb_torrent.Column.Hash+" AND mc.is_cached) LIMIT ", 1)
		args = append(args, storeArgs...)
	}
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hashes := []string{}
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, err
		}
		hashes = append(hashes, hash)
	}
	return hashes, rows.Err()
}

// GetForTorznab fetches the compact feed projection rather than the full
// parser record. Hash chunks keep requests below SQLite parameter limits.
func GetForTorznab(hashes []string) (map[string]TorrentInfo, error) {
	result := make(map[string]TorrentInfo, len(hashes))
	for chunk := range slices.Chunk(hashes, 400) {
		cond, args := db.InStringValues(chunk)
		query := `SELECT hash,t_title,category,audio,channels,codec,"group",languages,
			leechers,created_at,resolution,seeders,site,size,year,indexer,private
			FROM torrent_info WHERE hash ` + cond
		rows, err := db.Query(query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var item TorrentInfo
			if err := rows.Scan(
				&item.Hash, &item.TorrentTitle, &item.Category, &item.Audio,
				&item.Channels, &item.Codec, &item.Group, &item.Languages,
				&item.Leechers, &item.CreatedAt, &item.Resolution, &item.Seeders,
				&item.Site, &item.Size, &item.Year, &item.Indexer, &item.Private,
			); err != nil {
				rows.Close()
				return nil, err
			}
			result[item.Hash] = item
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return result, nil
}

// GetUnplayableHashes returns the torrents among hashes that a request should
// hide when no file is mapped to it. A torrent whose known files hold no video
// can never play. For an anime episode, a torrent MatchLab has finished
// mapping that holds more than one video is hidden too: a pending torrent may
// still get a mapping, and a single video is played as is.
func GetUnplayableHashes(hashes []string, animeEpisode bool) (map[string]bool, error) {
	result := map[string]bool{}
	for chunk := range slices.Chunk(hashes, 400) {
		cond, args := db.InStringValues(chunk)
		// The hashes limit both tables: from s.h alone, PostgreSQL may read all
		// of torrent_info for the join.
		rows, err := db.Query(
			"SELECT s.h, s.p, t.matchlab_mapped_at IS NOT NULL FROM "+ts.TableName+" s JOIN "+TableName+" t ON t.hash = s.h"+
				" WHERE s.h "+cond+" AND t.hash "+cond, slices.Concat(args, args)...,
		)
		if err != nil {
			return nil, err
		}
		videos := map[string]int{}
		mapped := map[string]bool{}
		for rows.Next() {
			var file ts.File
			var hash string
			var isMapped bool
			if err := rows.Scan(&hash, &file.Path, &isMapped); err != nil {
				rows.Close()
				return nil, err
			}
			mapped[hash] = isMapped
			file.Normalize()
			if file.IsVideo() {
				videos[hash]++
			} else if _, ok := videos[hash]; !ok {
				videos[hash] = 0
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		for hash, count := range videos {
			if count == 0 || (animeEpisode && count > 1 && mapped[hash]) {
				result[hash] = true
			}
		}
	}
	return result, nil
}
