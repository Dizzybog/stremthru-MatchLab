# StremThru MatchLab

A fork of [StremThru](https://github.com/MunifTanjim/stremthru) that uses [MatchLab](https://github.com/Dizzybog/MatchLab) to parse torrent titles and match them to IMDb and AniDB.

Everything StremThru already does works the same here: stores, proxy, Stremio addons, Torznab and the dashboard. For all of that, see the **[official StremThru documentation](https://docs.stremthru.13377001.xyz)**. This page only covers what the fork adds.

## What the fork adds

| Feature                                       | What it does                                                                                                        | How to turn it on                    |
| --------------------------------------------- | ------------------------------------------------------------------------------------------------------------------- | ------------------------------------ |
| [MatchLab matching](#matchlab-matching)       | MatchLab parses titles and maps torrents and their files to IMDb/AniDB, instead of the built-in parser and matchers | `STREMTHRU_INTEGRATION_MATCHLAB_URL` |
| [MatchLab premap](#matchlab-premap)           | Torz answers from stored MatchLab matches and refreshes sources in the background                                   | `STREMTHRU_FEATURE=+mlpremap`        |
| [Feed scraping](#feed-scraping)               | Reads the latest releases of an indexer every 10 minutes and searches for each title found                          | Dashboard checkbox per indexer       |
| [Indexer power states](#indexer-power-states) | Per indexer: on, feed only (searches feed titles, ignores requests) or off                                          | Dashboard power button               |
| [Store addon matching](#store-addon)          | The Store addon finds the right file in your debrid library through MatchLab                                        | Automatic with MatchLab              |
| [Reset and reprocess](#reset-and-reprocess)   | Remap all torrents, or selected ones, from the dashboard                                                            | Dashboard                            |
| [Smaller changes](#smaller-changes)           | Whole-series searches, automatic cleanup, faster debrid checks                                                      | Automatic                            |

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

There is also one new value for the existing `STREMTHRU_FEATURE` variable:

| Feature flag | Default | Description                                                               |
| ------------ | ------- | ------------------------------------------------------------------------- |
| `mlpremap`   | off     | Turns on [MatchLab premap](#matchlab-premap). Enable it with `+mlpremap`. |

## MatchLab matching

When a MatchLab URL is set, MatchLab does the parsing and matching:

- Every torrent title is parsed by MatchLab.
- Every torrent is matched to an IMDb title and, for anime, an AniDB entry.
- Every video file in a torrent gets its own episode, so season packs, absolute anime numbering and multi-season packs resolve to the right file.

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
- waits for your debrid services to confirm what is cached before it answers, so cached results are correct on the first response.

MatchLab premap needs MatchLab, because it relies on files being matched in advance. Without a MatchLab URL, StremThru uses the original Torz behaviour even with `+mlpremap` set. The flag was called `performance` before; StremThru now refuses to start with `+performance`, so update the setting.

## Feed scraping

In **Dashboard → Torrent → Indexers**, edit a Torznab or Jackett indexer and check **Scrape Feed (every 10 minutes)**.

Every 10 minutes StremThru then:

1. reads the indexer's newest releases and stores them: one page (more with **Pagination**), at most 100 per page unless **Limit** is set. See [Indexer Settings](./docs/stremio-addons/torz.md#indexer-settings);
2. identifies the title of each release (with MatchLab, or the built-in matcher without it);
3. queues an indexer search for that title, the same search a Stremio request would start. Series are searched without season or episode, which finds the most results.

The setting is off by default, works per indexer and respects the indexer's rate limits. Each cycle is logged with a short summary.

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

## Smaller changes

- **Whole-series searches:** a search for a series without season or episode searches the whole series, also for AniDB titles.
- **Automatic cleanup:** finished indexer searches older than 7 days are deleted daily, so the search queue does not grow forever.
- **Faster debrid checks:** Torz checks the cached status without loading every file of each season pack.
- **Largest file wins:** when several files match an episode, the largest video is picked, not a sample.
- **Web UI:** "Powered by MatchLab" is shown under the StremThru version.

## Everything else

Configuration, stores, addons, the dashboard and the API: see the [official StremThru documentation](https://docs.stremthru.13377001.xyz) and the [upstream repository](https://github.com/MunifTanjim/stremthru).

## License

Same as StremThru: see [LICENSE](./LICENSE).
