package znabsearch

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MunifTanjim/stremthru/internal/anidb"
	"github.com/MunifTanjim/stremthru/internal/imdb_title"
	"github.com/MunifTanjim/stremthru/internal/logger"
	"github.com/MunifTanjim/stremthru/internal/matchlab"
	nznc "github.com/MunifTanjim/stremthru/internal/newznab/client"
	"github.com/MunifTanjim/stremthru/internal/torrent_stream"
	tznc "github.com/MunifTanjim/stremthru/internal/torznab/client"
	"github.com/MunifTanjim/stremthru/internal/util"
	"github.com/MunifTanjim/stremthru/internal/znab"
)

var regexMultipleWhitespace = regexp.MustCompile(`\s+`)

func normalizeAnimeTitle(s string) string {
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, "-", " ")
	s = regexMultipleWhitespace.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

type QueryMeta struct {
	Titles     []string
	Year       int
	Season, Ep int
	// IsSeries is true for an IMDb series even without a season, so a
	// title-level id searches the whole series (all seasons and episodes).
	IsSeries bool
	// KnownTitles are the titles a result may carry: Titles and those of the
	// local datasets, which are too many to search for.
	KnownTitles []string
	// Numbered are anime searches by running number ("one piece 1089").
	Numbered []string
	// IMDbId is known for an anime when MatchLab links it to one.
	IMDbId string
	// IMDbIdFromStremId is set when MatchLab has no such link and IMDbId,
	// Season and Ep are those of nsid.IMDBSId.
	IMDbIdFromStremId bool
}

const matchLabTitlesTimeout = 5 * time.Second

// GetQueryMeta returns what to search for. MatchLab picks the few titles that
// releases use; the local datasets are used when it is off, down, too old or
// does not know the id.
func GetQueryMeta(log *logger.Logger, sid string) (*QueryMeta, *torrent_stream.NormalizedStremId, error) {
	meta, nsid, err := getLocalQueryMeta(log, sid)
	if nsid == nil {
		return meta, nsid, err
	}
	if matchlab.Enabled() && nsid.Id != "" {
		found, mErr := getMatchLabQueryMeta(nsid)
		if mErr != nil {
			log.Warn("MatchLab search titles failed, using local titles", "error", mErr, "sid", sid)
		} else if len(found.Titles) > 0 {
			found.KnownTitles = slices.Clone(found.Titles)
			if meta != nil {
				found.KnownTitles = append(found.KnownTitles, meta.Titles...)
			}
			return found, nsid, nil
		}
	}
	if meta != nil {
		meta.KnownTitles = meta.Titles
	}
	return meta, nsid, err
}

func getMatchLabQueryMeta(nsid *torrent_stream.NormalizedStremId) (*QueryMeta, error) {
	ctx, cancel := context.WithTimeout(context.Background(), matchLabTitlesTimeout)
	defer cancel()

	episode := util.SafeParseInt(nsid.Episode, 0)
	var found matchlab.SearchTitles
	var err error
	if nsid.IsAnime {
		found, err = matchlab.Default.TitlesForAniDB(ctx, nsid.Id, episode)
	} else {
		found, err = matchlab.Default.TitlesForIMDb(ctx, nsid.Id, util.SafeParseInt(nsid.Season, 0), episode)
	}
	if err != nil {
		return nil, err
	}
	meta := &QueryMeta{
		Titles:   found.Titles,
		Year:     found.Year,
		IsSeries: found.Type == "series",
		IMDbId:   found.IMDbId,
	}
	if !nsid.IsAnime {
		meta.Season = util.SafeParseInt(nsid.Season, 0)
		meta.Ep = episode
	} else if meta.IsSeries {
		// The first-air year of the series would hide its later parts.
		meta.Year = 0
		if found.Season > 0 {
			meta.Season, meta.Ep = found.Season, found.Episode
		}
	}
	if meta.IMDbId == "" && nsid.IMDBSId != "" {
		if imdbId, season, ep, isEpisode, ok := matchlab.ParseSID(nsid.IMDBSId); ok {
			meta.IMDbId, meta.IMDbIdFromStremId = imdbId, true
			if isEpisode {
				meta.IsSeries, meta.Season, meta.Ep, meta.Year = true, season, ep, 0
			}
		}
	}
	for _, item := range found.Anime {
		if item.Title == "" || item.Episode <= 0 {
			continue
		}
		q := item.Title + " " + util.ZeroPadInt(item.Episode, 2)
		if !slices.Contains(meta.Numbered, q) {
			meta.Numbered = append(meta.Numbered, q)
		}
	}
	return meta, nil
}

func getLocalQueryMeta(log *logger.Logger, sid string) (*QueryMeta, *torrent_stream.NormalizedStremId, error) {
	nsid, err := torrent_stream.NormalizeStreamId(sid)
	if err != nil {
		return nil, nil, err
	}

	meta := &QueryMeta{
		Titles: []string{},
	}

	if nsid.IsAnime {
		if aniEp := util.SafeParseInt(nsid.Episode, -1); aniEp != -1 {
			tvdbMaps, err := anidb.GetTVDBEpisodeMaps(nsid.Id, false)
			if err != nil {
				log.Error("failed to get AniDB-TVDB episode maps", "error", err, "anidb_id", nsid.Id)
				return nil, nsid, err
			}
			if epMap := tvdbMaps.GetByAnidbEpisode(aniEp); epMap != nil {
				ep := epMap.GetTMDBEpisode(aniEp)
				titles, err := anidb.GetTitlesByIds([]string{nsid.Id})
				if err != nil {
					log.Error("failed to get AniDB titles", "error", err, "anidb_id", nsid.Id)
					return nil, nsid, err
				}
				if len(titles) == 0 {
					log.Warn("AniDB title not found", "anidb_id", nsid.Id)
					return meta, nsid, nil
				}
				meta.Titles = make([]string, 0, len(titles))
				meta.Season = epMap.TVDBSeason
				meta.Ep = ep
				seenTitle := util.NewSet[string]()
				for i := range titles {
					title := &titles[i]
					normalizedTitle := normalizeAnimeTitle(title.Value)
					if seenTitle.Has(normalizedTitle) {
						continue
					}
					seenTitle.Add(normalizedTitle)
					meta.Titles = append(meta.Titles, normalizedTitle)
					if meta.Year == 0 && title.Year != "" {
						meta.Year = util.SafeParseInt(title.Year, 0)
					}
				}
			} else {
				log.Warn("AniDB episode map not found", "anidb_id", nsid.Id, "episode", aniEp)
			}
		} else {
			// A title-level AniDB id ("anidb:17617", as the feed scraper
			// queues) searches the whole work by its titles.
			titles, err := anidb.GetTitlesByIds([]string{nsid.Id})
			if err != nil {
				log.Error("failed to get AniDB titles", "error", err, "anidb_id", nsid.Id)
				return nil, nsid, err
			}
			meta.IsSeries = true
			seenTitle := util.NewSet[string]()
			for i := range titles {
				normalizedTitle := normalizeAnimeTitle(titles[i].Value)
				if seenTitle.Has(normalizedTitle) {
					continue
				}
				seenTitle.Add(normalizedTitle)
				meta.Titles = append(meta.Titles, normalizedTitle)
			}
			if len(meta.Titles) == 0 {
				log.Warn("AniDB title not found", "anidb_id", nsid.Id)
			}
		}
	} else {
		it, err := imdb_title.Get(nsid.Id)
		if err != nil {
			log.Error("failed to get IMDB title", "error", err, "imdb_id", nsid.Id)
			return nil, nsid, err
		}
		if it == nil {
			log.Warn("IMDB title not found", "imdb_id", nsid.Id)
			return meta, nsid, nil
		}
		meta.Titles = append(meta.Titles, it.Title)
		if it.OrigTitle != "" && it.OrigTitle != it.Title {
			meta.Titles = append(meta.Titles, it.OrigTitle)
		}
		if it.Year > 0 {
			meta.Year = it.Year
		}
		meta.IsSeries = imdb_title.IMDBTitleType(it.Type).IsShow()
		if nsid.IsSeries() {
			meta.Season = util.SafeParseInt(nsid.Season, 0)
			meta.Ep = util.SafeParseInt(nsid.Episode, 0)
		}
	}
	return meta, nsid, nil
}

type IndexerQuery struct {
	Header  http.Header
	Query   url.Values
	IsExact bool
}

type QueryBuilderConfig struct {
	Meta       *QueryMeta
	NSId       *torrent_stream.NormalizedStremId
	SearchMode string // auto / query
}

func BuildQueriesForTorznab(client tznc.Indexer, conf QueryBuilderConfig) (map[string][]IndexerQuery, error) {
	nsid, meta, searchMode := conf.NSId, conf.Meta, conf.SearchMode
	if searchMode == "" {
		searchMode = "auto"
	}
	// A series id without a season searches the whole series: no season,
	// episode or first-air year narrows it (most results).
	series := nsid.IsSeries() || meta.IsSeries
	wholeSeries := series && nsid.Season == "" && nsid.Episode == ""

	queriesBySid := map[string][]IndexerQuery{}

	query, err := client.NewSearchQuery(func(caps znab.Caps) znab.Function {
		if series && caps.SupportsFunction(znab.FunctionSearchTV) {
			return znab.FunctionSearchTV
		}
		if caps.SupportsFunction(znab.FunctionSearchMovie) {
			return znab.FunctionSearchMovie
		}
		return znab.FunctionSearch
	})
	if err != nil {
		return nil, err
	}

	query.SetLimit(-1)
	if searchMode != "query" && !nsid.IsAnime && query.IsSupported(znab.SearchParamIMDBId) {
		query.Set(znab.SearchParamIMDBId, nsid.Id)
		sid := nsid.ToClean()
		isExact := !series

		if series {
			if query.IsSupported(znab.SearchParamSeason) && nsid.Season != "" {
				query.Set(znab.SearchParamSeason, nsid.Season)
				if query.IsSupported(znab.SearchParamEp) && nsid.Episode != "" {
					query.Set(znab.SearchParamEp, nsid.Episode)
					isExact = true
					sid = nsid.ToClean() + ":" + nsid.Season + ":" + nsid.Episode
				} else {
					sid = nsid.ToClean() + ":" + nsid.Season
				}
			}
		}

		queriesBySid[sid] = append(queriesBySid[sid], IndexerQuery{
			Query:   query.Clone().Values(),
			IsExact: isExact,
		})
	} else {
		query.SetT(znab.FunctionSearch)
		supportsYear := query.IsSupported(znab.SearchParamYear)
		if supportsYear && meta.Year != 0 && !wholeSeries {
			query.Set(znab.SearchParamYear, strconv.Itoa(meta.Year))
		}

		for _, title := range meta.Titles {
			var q strings.Builder
			q.WriteString(title)

			if series {
				sid := nsid.ToClean()
				queriesBySid[sid] = append(queriesBySid[sid], IndexerQuery{
					Query: query.Clone().Set(znab.SearchParamQ, q.String()).Values(),
				})

				if meta.Season > 0 {
					q.WriteString(" S")
					q.WriteString(util.ZeroPadInt(meta.Season, 2))
					sid := nsid.ToClean() + ":" + nsid.Season
					queriesBySid[sid] = append(queriesBySid[sid], IndexerQuery{
						Query: query.Clone().Set(znab.SearchParamQ, q.String()).Values(),
					})

					if meta.Ep > 0 {
						q.WriteString("E")
						q.WriteString(util.ZeroPadInt(meta.Ep, 2))
						sid := nsid.ToClean() + ":" + nsid.Season + ":" + nsid.Episode
						queriesBySid[sid] = append(queriesBySid[sid], IndexerQuery{
							Query: query.Clone().Set(znab.SearchParamQ, q.String()).Values(),
						})
					}
				}
			} else {
				if meta.Year > 0 && !supportsYear {
					q.WriteString(" ")
					q.WriteString(strconv.Itoa(meta.Year))
				}
				sid := nsid.ToClean()
				queriesBySid[sid] = append(queriesBySid[sid], IndexerQuery{
					Query: query.Clone().Set(znab.SearchParamQ, q.String()).Values(),
				})
			}
		}

		if series && nsid.Episode != "" {
			sid := nsid.ToClean() + ":" + nsid.Season + ":" + nsid.Episode
			for _, q := range meta.Numbered {
				queriesBySid[sid] = append(queriesBySid[sid], IndexerQuery{
					Query: query.Clone().Set(znab.SearchParamQ, q).Values(),
				})
			}
		}
	}

	return queriesBySid, nil
}

func BuildQueriesForNewznab(client nznc.Indexer, conf QueryBuilderConfig) (map[string][]IndexerQuery, error) {
	nsid, meta := conf.NSId, conf.Meta

	queriesBySid := map[string][]IndexerQuery{}

	query, err := client.NewSearchQuery(func(caps *znab.Caps) znab.Function {
		if nsid.IsSeries() && caps.SupportsFunction(znab.FunctionSearchTV) {
			return znab.FunctionSearchTV
		}
		if caps.SupportsFunction(znab.FunctionSearchMovie) {
			return znab.FunctionSearchMovie
		}
		return znab.FunctionSearch
	})
	if err != nil {
		return nil, err
	}

	query.SetLimit(-1)
	if !nsid.IsAnime && query.IsSupported(znab.SearchParamIMDBId) {
		query.Set(znab.SearchParamIMDBId, strings.TrimPrefix(nsid.Id, "tt"))
		sid := nsid.ToClean()
		isExact := !nsid.IsSeries()

		if nsid.IsSeries() {
			if query.IsSupported(znab.SearchParamSeason) && nsid.Season != "" {
				query.Set(znab.SearchParamSeason, nsid.Season)
				if query.IsSupported(znab.SearchParamEp) && nsid.Episode != "" {
					query.Set(znab.SearchParamEp, nsid.Episode)
					isExact = true
					sid = nsid.ToClean() + ":" + nsid.Season + ":" + nsid.Episode
				} else {
					sid = nsid.ToClean() + ":" + nsid.Season
				}
			}
		}

		queriesBySid[sid] = append(queriesBySid[sid], IndexerQuery{
			Header:  query.GetHeader(),
			Query:   query.Clone().Values(),
			IsExact: isExact,
		})
	} else {
		query.SetT(znab.FunctionSearch)
		supportsYear := query.IsSupported(znab.SearchParamYear)
		if supportsYear && meta.Year != 0 {
			query.Set(znab.SearchParamYear, strconv.Itoa(meta.Year))
		}

		for _, title := range meta.Titles {
			var q strings.Builder
			q.WriteString(title)

			if nsid.IsSeries() {
				sid := nsid.ToClean()
				queriesBySid[sid] = append(queriesBySid[sid], IndexerQuery{
					Header: query.GetHeader(),
					Query:  query.Clone().Set(znab.SearchParamQ, q.String()).Values(),
				})

				if meta.Season > 0 {
					q.WriteString(" S")
					q.WriteString(util.ZeroPadInt(meta.Season, 2))
					sid := nsid.ToClean() + ":" + nsid.Season
					queriesBySid[sid] = append(queriesBySid[sid], IndexerQuery{
						Header: query.GetHeader(),
						Query:  query.Clone().Set(znab.SearchParamQ, q.String()).Values(),
					})

					if meta.Ep > 0 {
						q.WriteString("E")
						q.WriteString(util.ZeroPadInt(meta.Ep, 2))
						sid := nsid.ToClean() + ":" + nsid.Season + ":" + nsid.Episode
						queriesBySid[sid] = append(queriesBySid[sid], IndexerQuery{
							Header: query.GetHeader(),
							Query:  query.Clone().Set(znab.SearchParamQ, q.String()).Values(),
						})
					}
				}
			} else if meta.Year > 0 {
				if !supportsYear {
					q.WriteString(" ")
					q.WriteString(strconv.Itoa(meta.Year))
				}
				sid := nsid.ToClean()
				queriesBySid[sid] = append(queriesBySid[sid], IndexerQuery{
					Header: query.GetHeader(),
					Query:  query.Clone().Set(znab.SearchParamQ, q.String()).Values(),
				})
			}
		}
	}

	return queriesBySid, nil
}
