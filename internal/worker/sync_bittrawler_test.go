package worker

import (
	"testing"

	"github.com/MunifTanjim/stremthru/internal/bittrawler"
)

func TestBittrawlerTorrentFiles(t *testing.T) {
	single := bittrawlerTorrentFiles(&bittrawler.Torrent{PrimaryFile: "a/Movie.mkv", FilesCount: 1, Size: 42})
	if len(single) != 1 || single[0].Path != "/a/Movie.mkv" || single[0].Name != "Movie.mkv" || single[0].Idx != 0 || single[0].Size != 42 {
		t.Fatalf("single = %+v", single)
	}
	pack := bittrawlerTorrentFiles(&bittrawler.Torrent{PrimaryFile: "S01/E01.mp4", FilesCount: 8, Size: 42})
	if len(pack) != 1 || pack[0].Idx != -1 || pack[0].Size != -1 {
		t.Fatalf("pack = %+v", pack)
	}
	if bittrawlerTorrentFiles(&bittrawler.Torrent{PrimaryFile: "setup.exe", FilesCount: 1}) != nil ||
		bittrawlerTorrentFiles(&bittrawler.Torrent{FilesCount: -1}) != nil {
		t.Fatal("non-video kept")
	}
	if bittrawlerTorrentFiles(&bittrawler.Torrent{PrimaryFile: "VIDEO_TS/VTS_01_1.VOB", FilesCount: 30}) == nil {
		t.Fatal("disc file dropped")
	}
}
