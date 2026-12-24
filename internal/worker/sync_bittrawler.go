package worker

import (
	"errors"
	"strconv"
	"strings"

	"github.com/MunifTanjim/stremthru/core"
	"github.com/MunifTanjim/stremthru/internal/bittrawler"
	"github.com/MunifTanjim/stremthru/internal/config"
	"github.com/MunifTanjim/stremthru/internal/kv"
	"github.com/MunifTanjim/stremthru/internal/matchlab"
	"github.com/MunifTanjim/stremthru/internal/torrent_info"
	ts "github.com/MunifTanjim/stremthru/internal/torrent_stream"
)

// The store schema the shard query is written for.
const bittrawlerStoreSchema = 1

// Last synced row id per monthly shard: ids are only comparable within a shard.
var syncBittrawlerCursor = kv.NewKVStore[map[string]int64](&kv.KVStoreConfig{
	Type: "job:sync-bittrawler:cursor",
})

// ResetSyncBittrawlerCursor makes the next run import every shard from the start.
func ResetSyncBittrawlerCursor() error {
	mutex.Lock()
	defer mutex.Unlock()
	if running_worker.sync_bittrawler {
		return ErrInProgress
	}
	return syncBittrawlerCursor.Del("shard_id")
}

// bittrawlerTorrentFiles builds the file list from what BitTrawler keeps: the
// primary (largest playable) file only. Its index is known only when it is the
// torrent's single file.
func bittrawlerTorrentFiles(t *bittrawler.Torrent) ts.Files {
	if t.PrimaryFile == "" {
		return nil
	}
	path := t.PrimaryFile
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	name := path[strings.LastIndex(path, "/")+1:]
	if !core.HasVideoExtension(name) && !isWhitelistedDiscFile(name) {
		return nil
	}
	file := ts.File{Path: path, Name: name, Idx: -1, Size: -1, Source: string(torrent_info.TorrentInfoSourceDHT)}
	if t.FilesCount == 1 {
		file.Idx, file.Size = 0, t.Size
	}
	return ts.Files{file}
}

// isWhitelistedDiscFile accepts disc images, which are not video extensions.
func isWhitelistedDiscFile(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".vob") || strings.HasSuffix(lower, ".iso")
}

// InitSyncBittrawlerWorker imports new torrents shard by shard. The cursor is saved
// after every batch, so an interrupted run continues where it stopped.
func InitSyncBittrawlerWorker(conf *WorkerConfig) *Worker {
	conf.Executor = func(w *Worker) error {
		log := w.Log

		if !matchlab.Enabled() && !isIMDBSyncedInLast24Hours() {
			log.Info("IMDB not synced yet today, skipping")
			return nil
		}

		if schema, err := bittrawler.GetStoreSchema(); err != nil {
			return err
		} else if schema != bittrawlerStoreSchema {
			return errors.New("unsupported bittrawler store schema: " + strconv.Itoa(schema))
		}

		months, paths, err := bittrawler.ListShards(config.Integration.Bittrawler.DataDir)
		if err != nil {
			return err
		}
		if len(months) == 0 {
			return errors.New("no bittrawler shards (torrents-*.db) in " + config.Integration.Bittrawler.DataDir)
		}

		cursor := map[string]int64{}
		if err := syncBittrawlerCursor.GetValue("shard_id", &cursor); err != nil {
			return err
		}
		if cursor == nil {
			cursor = map[string]int64{}
		}

		totalCount := 0
		limit := 500
		for _, month := range months {
			err := func() error {
				database, err := bittrawler.OpenShard(paths[month])
				if err != nil {
					return err
				}
				defer database.Close()

				for {
					items, err := bittrawler.GetTorrents(database, cursor[month], limit)
					if err != nil {
						return err
					}

					torrents := make([]torrent_info.TorrentInfoInsertData, 0, len(items))
					for i := range items {
						t := &items[i]
						if files := bittrawlerTorrentFiles(t); files != nil {
							torrents = append(torrents, torrent_info.TorrentInfoInsertData{
								Hash:         t.Hash,
								TorrentTitle: t.Title,
								Size:         t.Size,
								Source:       torrent_info.TorrentInfoSourceDHT,
								Seeders:      t.Seeders,
								Leechers:     t.Leechers,
								Files:        files,
							})
						}
					}

					if err := torrent_info.Upsert(torrents, "", false); err != nil {
						return err
					}
					totalCount += len(torrents)
					log.Info("upserted torrents", "shard", month, "count", len(torrents), "total_count", totalCount)

					if len(items) > 0 {
						cursor[month] = items[len(items)-1].Id
						if err := syncBittrawlerCursor.Set("shard_id", cursor); err != nil {
							return err
						}
					}
					if len(items) < limit {
						return nil
					}
				}
			}()
			if err != nil {
				return err
			}
		}

		// Forget shards BitTrawler has dropped through retention.
		for month := range cursor {
			if _, ok := paths[month]; !ok {
				delete(cursor, month)
			}
		}
		return syncBittrawlerCursor.Set("shard_id", cursor)
	}

	return NewWorker(conf)
}
