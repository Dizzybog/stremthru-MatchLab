package bittrawler

import (
	"database/sql"
	"encoding/hex"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
)

// Torrent is one row of a shard. FilesCount is -1 and PrimaryFile is empty when
// BitTrawler does not know them.
type Torrent struct {
	Id          int64
	Hash        string
	Title       string
	Size        int64
	Category    int
	FilesCount  int
	PrimaryFile string
	Seeders     int
	Leechers    int
}

// ListShards returns BitTrawler's monthly shard files (torrents-YYYY-MM.db),
// keyed by month, oldest first.
func ListShards(dir string) ([]string, map[string]string, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "torrents-*.db"))
	if err != nil {
		return nil, nil, err
	}
	byMonth := make(map[string]string, len(paths))
	months := make([]string, 0, len(paths))
	for _, path := range paths {
		month := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "torrents-"), ".db")
		byMonth[month] = path
		months = append(months, month)
	}
	sort.Strings(months)
	return months, byMonth, nil
}

// OpenShard opens a shard read-only; BitTrawler stays its only writer.
func OpenShard(path string) (*sql.DB, error) {
	return sql.Open("sqlite3", "file:"+(&url.URL{Path: path}).EscapedPath()+"?mode=ro&_busy_timeout=10000")
}

// Movies (2000-2999) and TV (5000-5999), BitTrawler's Newznab categories. The
// worker keeps only rows whose primary file is a video.
var query_get_torrents = `
SELECT id, info_hash, name, size, category,
       coalesce(files_count, -1), coalesce(primary_file, ''),
       seeders, leechers
FROM torrents
WHERE id > ?
  AND ((category >= 2000 AND category < 3000) OR (category >= 5000 AND category < 6000))
ORDER BY id
LIMIT ?
`

// GetTorrents returns up to limit movie and TV torrents of a shard with an id
// above afterId, in id order.
func GetTorrents(db *sql.DB, afterId int64, limit int) ([]Torrent, error) {
	rows, err := db.Query(query_get_torrents, afterId, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	torrents := make([]Torrent, 0, limit)
	for rows.Next() {
		t := Torrent{}
		hash := []byte{}
		if err := rows.Scan(&t.Id, &hash, &t.Title, &t.Size, &t.Category, &t.FilesCount, &t.PrimaryFile, &t.Seeders, &t.Leechers); err != nil {
			return nil, err
		}
		t.Hash = hex.EncodeToString(hash)
		torrents = append(torrents, t)
	}
	return torrents, rows.Err()
}
