# BitTrawler

[BitTrawler](https://github.com/BitTrawler/bittrawler) crawls the BitTorrent DHT into local SQLite files. The `sync-bittrawler` worker imports its movie and TV torrents into StremThru's torrent index every hour, the same way `sync-bitmagnet` imports from Bitmagnet.

## How it works

- The worker checks `GET /version` on BitTrawler and stops if its store schema is not the one it was written for (`1`).
- It reads the monthly shard files (`torrents-YYYY-MM.db`) straight from BitTrawler's data directory, read-only. BitTrawler stays the only writer.
- Movies (2000–2999) and TV (5000–5999) whose primary file is a video (or `.vob`/`.iso`) are imported. Other categories are skipped, including Other (8000–8999), which holds releases BitTrawler could not place.
- Progress is a last-seen row id per shard, so each run only reads new rows. Reset it from the dashboard's Workers page to import everything again.

BitTrawler keeps only the primary file of a torrent, not the full file list. For a single-file torrent that file is imported with its index and size; for a multi-file torrent only its name is known, and the full file list is filled in later, for example from a debrid store.

## Configuration

| Variable                                    | Description                                               |
| ------------------------------------------- | --------------------------------------------------------- |
| `STREMTHRU_INTEGRATION_BITTRAWLER_BASE_URL` | BitTrawler's web address, e.g. `http://host:6684`         |
| `STREMTHRU_INTEGRATION_BITTRAWLER_DATA_DIR` | Where BitTrawler's `/data` volume is mounted in StremThru |

Both must be set to enable the worker.

## Docker Compose

Mount BitTrawler's data volume into StremThru. When the two run in different Compose projects, the volume's real name is `<project>_bittrawler`; see `docker volume ls`.

```yaml
services:
  stremthru:
    environment:
      STREMTHRU_INTEGRATION_BITTRAWLER_BASE_URL: http://bittrawler-host:6684
      STREMTHRU_INTEGRATION_BITTRAWLER_DATA_DIR: /bittrawler
    volumes:
      # Not :ro: SQLite readers of a WAL database need to write the -shm file.
      - bittrawler:/bittrawler

volumes:
  bittrawler:
    external: true
    name: bittrawler_bittrawler
```

StremThru and BitTrawler must run on the same host, and the volume must be local disk, never NFS or SMB.
