package bittrawler

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func TestShardRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "torrents-2026-12.db")
	w, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Exec(`PRAGMA journal_mode=WAL;
CREATE TABLE torrents (id INTEGER PRIMARY KEY, info_hash BLOB NOT NULL, name TEXT NOT NULL, size INTEGER NOT NULL,
 created_at INTEGER NOT NULL, category INTEGER NOT NULL, content_id INTEGER, seasons TEXT, episodes TEXT, kind TEXT,
 air_date TEXT, files_count INTEGER, primary_file TEXT, seeders INTEGER NOT NULL, leechers INTEGER NOT NULL);
INSERT INTO torrents (info_hash,name,size,created_at,category,files_count,primary_file,seeders,leechers) VALUES
 (x'0102030405060708090a0b0c0d0e0f1011121314','Movie.2024.1080p',100,1,2040,1,'Movie.2024.1080p.mkv',5,1),
 (x'0202030405060708090a0b0c0d0e0f1011121314','Some.Album',100,2,3000,10,'01.flac',0,0),
 (x'0302030405060708090a0b0c0d0e0f1011121314','Show.S01',900,3,5040,NULL,NULL,2,0),
 (x'0402030405060708090a0b0c0d0e0f1011121314','Anime - 10',300,4,8000,1,'Anime - 10.mkv',1,0);`); err != nil {
		t.Fatal(err)
	}

	months, paths, err := ListShards(dir)
	if err != nil || len(months) != 1 || months[0] != "2026-12" || paths["2026-12"] != path {
		t.Fatalf("ListShards = %v %v %v", months, paths, err)
	}

	r, err := OpenShard(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got, err := GetTorrents(r, 0, 1)
	if err != nil || len(got) != 1 || got[0].Hash != "0102030405060708090a0b0c0d0e0f1011121314" || got[0].FilesCount != 1 {
		t.Fatalf("first page = %+v %v", got, err)
	}
	// The audio row is skipped; NULL files_count reads as unknown.
	got, err = GetTorrents(r, got[0].Id, 10)
	if err != nil || len(got) != 2 || got[1].Category != 8000 || got[0].Title != "Show.S01" || got[0].FilesCount != -1 || got[0].PrimaryFile != "" {
		t.Fatalf("second page = %+v %v", got, err)
	}
	if _, err := r.Exec("DELETE FROM torrents"); err == nil {
		t.Fatal("shard opened writable")
	}
}
