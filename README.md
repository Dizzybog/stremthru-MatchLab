# StremThru MatchLab

A fork of [StremThru](https://github.com/MunifTanjim/stremthru) that uses [MatchLab](https://github.com/Dizzybog/MatchLab) to parse torrent titles and match them to IMDb and AniDB.

Everything StremThru already does works the same here: stores, proxy, Stremio addons, Torznab and the dashboard. For all of that, see the **[official StremThru documentation](https://docs.stremthru.13377001.xyz)**. This page only covers what the fork adds.

## What the fork adds

| Feature                                       | What it does                                                                                                        | How to turn it on                    |
| --------------------------------------------- | ------------------------------------------------------------------------------------------------------------------- | ------------------------------------ |
| [MatchLab matching](#matchlab-matching)       | MatchLab parses titles and maps torrents and their files to IMDb/AniDB, instead of the built-in parser and matchers | `STREMTHRU_INTEGRATION_MATCHLAB_URL` |
| [MatchLab premap](#matchlab-premap)           | Torz answers from stored MatchLab matches and refreshes sources in the background                                   | `STREMTHRU_FEATURE=+mlpremap`        |
| [BitTrawler import](#bittrawler-import)       | Imports movies and TV torrents from a BitTrawler DHT crawler every hour                                             | `STREMTHRU_INTEGRATION_BITTRAWLER_*` |
| [Feed scraping](#feed-scraping)               | Reads the latest releases of an indexer every 10 minutes and searches for each title found                          | Dashboard checkbox per indexer       |
| [Indexer settings](#indexer-settings)         | Page size and pagination per indexer                                                                                | Dashboard, per indexer               |
| [Indexer power states](#indexer-power-states) | Per indexer: on, feed only (searches feed titles, ignores requests) or off                                          | Dashboard power button               |
| [Store addon matching](#store-addon)          | The Store addon finds the right file in your debrid library through MatchLab                                        | Automatic with MatchLab              |
| [Reset and reprocess](#reset-and-reprocess)   | Remap all torrents, or selected ones, from the dashboard                                                            | Dashboard                            |
| [Torrent purge](#torrent-purge)               | Removes torrents without video, very small ones and, if you choose, those without a match                           | Dashboard, manually or daily         |
| [Smaller changes](#smaller-changes)           | Whole-series searches, automatic cleanup, faster database queries                                                   | Automatic                            |

## Docker image

```
ghcr.io/dizzybog/stremthru-matchlab:latest
```

The image is built for `linux/amd64` and `linux/arm64`. It is a drop-in replacement for the StremThru image: keep your existing configuration and database, then add the new variables below.

## New environment variables

| Variable                                     | Default   | Description                                                                                                            |
| -------------------------------------------- | --------- | ---------------------------------------------------------------------------------------------------------------------- |
| `STREMTHRU_INTEGRATION_MATCHLAB_URL`         | _(empty)_ | Base URL of your MatchLab server, e.g. `http://matchlab:8765`. Empty means MatchLab is off. `MATCHLAB_URL` also works. |
| `STREMTHRU_INTEGRATION_MATCHLAB_TIMEOUT`     | `10s`     | Timeout for each MatchLab request.                                                                                     |
| `STREMTHRU_INTEGRATION_MATCHLAB_CONCURRENCY` | `8`       | Maximum simultaneous requests to MatchLab (1–64).                                                                      |
| `STREMTHRU_INTEGRATION_BITTRAWLER_BASE_URL`  | _(empty)_ | BitTrawler's web address, e.g. `http://host:6684`.                                                                     |
| `STREMTHRU_INTEGRATION_BITTRAWLER_DATA_DIR`  | _(empty)_ | Where BitTrawler's data volume is mounted in StremThru. Both BitTrawler variables are needed to turn it on.            |

There is also one new value for the existing `STREMTHRU_FEATURE` variable:

| Feature flag | Default | Description                                                               |
| ------------ | ------- | ------------------------------------------------------------------------- |
| `mlpremap`   | off     | Turns on [MatchLab premap](#matchlab-premap). Enable it with `+mlpremap`. |

## MatchLab matching

When a MatchLab URL is set, MatchLab does the parsing and matching:

- Every torrent title is parsed by MatchLab.
- Every torrent is matched to an IMDb title and, for anime, an AniDB entry.
- Every video file in a torrent gets its own episode, so season packs, absolute anime numbering and multi-season packs resolve to the right file. A double episode (`S01E01-E02`) is found under its first episode.
- A torrent without a match is tried again after 7, 30 and then every 90 days, so improved MatchLab rules reach it. A torrent whose files or title change goes back in the queue at once.

The built-in IMDb and AniDB matchers are not used while MatchLab is on. If MatchLab is unreachable, StremThru waits and retries; it does not fall back to the built-in matchers.

**Set it up:**

1. Run a MatchLab server. See the [MatchLab repository](https://github.com/Dizzybog/MatchLab).
2. Put StremThru and MatchLab on the same Docker network.
3. Add the URL to the StremThru service:

   ```yaml
   services:
     stremthru:
       image: ghcr.io/dizzybog/stremthru-matchlab:latest
       environment:
         STREMTHRU_INTEGRATION_MATCHLAB_URL: http://matchlab:8765
   ```

4. Start StremThru. Existing torrents are matched again in the background. Follow the progress under **Dashboard → Workers → Map IMDb/AniDB via MatchLab**.

Notes:

- Use the base URL only, without `/match` or `/parse`.
- The `anime` feature flag is not needed: MatchLab also maps anime with it off. `+anime` only turns on StremThru's own anime data sync.
- To go back to the built-in matchers, remove the URL and restart. Torrents are then parsed and matched again by the built-in workers.

More detail on the mapping queue, retries and the dashboard is in [docs/integrations/matchlab.md](./docs/integrations/matchlab.md).

## MatchLab premap

```env
STREMTHRU_FEATURE=+mlpremap
```

Combine it with other flags as usual, for example `+mlpremap,+anime`.

With MatchLab premap on, the Torz addon:

- answers from the torrents and file matches already stored, instead of searching and matching while you wait;
- refreshes peers and indexers in the background, so new results show up on the next request;
- waits for your debrid services to confirm what is cached before it answers, so cached results are correct on the first response;
- checks season packs whose files are not known yet in the background. A cached pack shows up once MatchLab has mapped its files. An uncached pack is shown as uncached if its season is known (for anime, also when it is not).

MatchLab premap needs MatchLab, because it relies on files being matched in advance. Without a MatchLab URL, StremThru uses the original Torz behaviour even with `+mlpremap` set. The flag was called `performance` before; StremThru now refuses to start with `+performance`, so update the setting.

## BitTrawler import

[BitTrawler](https://github.com/BitTrawler/bittrawler) crawls the BitTorrent DHT into local SQLite files. With both `STREMTHRU_INTEGRATION_BITTRAWLER_*` variables set, StremThru reads new torrents from those files every hour:

- only movies (2000–2999) and TV (5000–5999) whose main file is a video are imported; every other category is skipped;
- progress is saved, so each run reads only new torrents. Reset it under **Dashboard → Workers** to import everything again.

StremThru and BitTrawler must run on the same host. See [docs/integrations/bittrawler.md](./docs/integrations/bittrawler.md) for a Docker Compose example.

## Feed scraping

In **Dashboard → Torrent → Indexers**, edit a Torznab or Jackett indexer and check **Scrape Feed (every 10 minutes)**.

Every 10 minutes StremThru then:

1. reads the indexer's newest releases and stores them: one page (more with **Pagination**), at most 100 per page unless **Limit** is set. See [Indexer settings](#indexer-settings);
2. identifies the title of each release (with MatchLab, or the built-in matcher without it);
3. queues an indexer search for that title, the same search a Stremio request would start. Series are searched without season or episode, which finds the most results.

The setting is off by default, works per indexer and respects the indexer's rate limits. Each cycle is logged with a short summary.

## Indexer settings

Each Torznab or Jackett indexer has advanced settings in the same dialog. They apply to background searches and to feed scraping: **Limit** (results per page), **Pagination**, **Max Pages** and **Auto Max Pages** (keep going until nothing new turns up). By default one page is read. Details are in [docs/stremio-addons/torz.md](./docs/stremio-addons/torz.md#indexer-settings).

## Indexer power states

The power button of a Torznab indexer in the dashboard cycles through three states:

| State              | Scrapes its own feed      | Searches titles found in feeds | Searches titles from Stremio requests |
| ------------------ | ------------------------- | ------------------------------ | ------------------------------------- |
| On (green)         | If Scrape Feed is checked | Yes                            | Yes                                   |
| Feed only (yellow) | If Scrape Feed is checked | Yes, from every indexer's feed | No                                    |
| Off (red)          | If Scrape Feed is checked | No                             | No                                    |

## Store addon

With MatchLab on, the Store addon (your debrid library in Stremio) looks up the episode or movie you open through MatchLab's file matches. It finds the right file even when the torrent name differs from the title (for example _Sousou no Frieren_ for _Frieren_) or when files use absolute numbering. Torrents MatchLab has not mapped yet are matched by name, as before.

## Reset and reprocess

- **Reset all mappings:** open **Dashboard → Workers → Map IMDb/AniDB via MatchLab** and choose **Reset MatchLab Mapping**.
  - All torrents are queued for MatchLab again. Existing results stay visible until each torrent is remapped.
  - Check **Also reset parsing** to parse every title again too.
  - The reset runs in the background, and its status is shown in the dashboard.
- **Reprocess selected torrents:** in **Dashboard → Torrent → Info**, select torrents and choose **Reprocess**. With MatchLab on, they are sent to MatchLab again.

## Torrent purge

**Dashboard → Settings → Maintenance → Torrent Purge** removes torrents you have no use for. Choose the filters, then press **Purge** or turn on the daily run:

| Filter                                     | Removes                                                                          | Always kept                                                                          |
| ------------------------------------------ | -------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------ |
| No video (on by default)                   | Torrents whose known files hold no video                                         | Torrents without known files, or whose known files are under 90% of the torrent size |
| Smaller than 15 MB                         | Torrents under 15 MB                                                             | Torrents of unknown size                                                             |
| No match and no quality, season or episode | Torrents without an IMDb or anime match whose title does not look like a release | Torrents that have not been parsed or matched yet                                    |

- Removed torrents cannot be restored, but come back if a source finds them again.
- It runs in the background in small batches. The daily run checks only what changed since the last run.
- It works with and without MatchLab.

## Smaller changes

- **Whole-series searches:** a search for a series without season or episode searches the whole series, also for AniDB titles.
- **Automatic cleanup:** finished indexer searches older than 7 days are deleted daily, so the search queue does not grow forever.
- **Faster debrid checks:** Torz checks the cached status without loading every file of each season pack.
- **Largest file wins:** when several files match an episode, the largest video is picked, not a sample.
- **Short titles:** titles made of common words, such as _From_ or _It_, can be found in title searches.
- **Fewer deadlocks:** database writes lock rows in the same order, and a write that still deadlocks is retried.
- **Faster database queries:** large lookups and idle background jobs read only the rows they need, not the whole torrent table.
- **Web UI:** "Powered by MatchLab" is shown under the StremThru version.

## Everything else

Configuration, stores, addons, the dashboard and the API: see the [official StremThru documentation](https://docs.stremthru.13377001.xyz) and the [upstream repository](https://github.com/MunifTanjim/stremthru).

## License

Same as StremThru: see [LICENSE](./LICENSE).
