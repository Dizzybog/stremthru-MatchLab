package stremio_torz

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/MunifTanjim/go-ptt"
	"github.com/MunifTanjim/stremthru/core"
	"github.com/MunifTanjim/stremthru/internal/buddy"
	"github.com/MunifTanjim/stremthru/internal/config"
	"github.com/MunifTanjim/stremthru/internal/matchlab"
	"github.com/MunifTanjim/stremthru/internal/shared"
	stremio_shared "github.com/MunifTanjim/stremthru/internal/stremio/shared"
	stremio_transformer "github.com/MunifTanjim/stremthru/internal/stremio/transformer"
	"github.com/MunifTanjim/stremthru/internal/torrent_info"
	"github.com/MunifTanjim/stremthru/internal/torrent_stream"
	tznc "github.com/MunifTanjim/stremthru/internal/torznab/client"
	torznab_indexer_syncinfo "github.com/MunifTanjim/stremthru/internal/torznab/indexer/syncinfo"
	"github.com/MunifTanjim/stremthru/internal/torznab/jackett"
	"github.com/MunifTanjim/stremthru/internal/util"
	znabsearch "github.com/MunifTanjim/stremthru/internal/znab/search"
	"github.com/MunifTanjim/stremthru/store"
	"github.com/MunifTanjim/stremthru/stremio"
	"github.com/alitto/pond/v2"
)

var streamTemplate = stremio_transformer.StreamTemplateDefault
var streamTemplateForStores = stremio_transformer.NewStreamTemplateForStores(streamTemplate)

type WrappedStream struct {
	*stremio.Stream
	R           *stremio_transformer.StreamExtractorResult
	torrentLink string
}

func (s WrappedStream) IsSortable() bool {
	return s.R != nil
}

func (s WrappedStream) GetQuality() string {
	return s.R.Quality
}

func (s WrappedStream) GetResolution() string {
	return s.R.Resolution
}

func (s WrappedStream) GetSize() string {
	if s.R.File.Size != "" {
		return s.R.File.Size
	}
	return s.R.Size
}

func (s WrappedStream) GetHDR() string {
	return strings.Join(s.R.HDR, "|")
}

// matchesTitle reports whether parsedTitle is close to any of the query
// titles, given already normalized with normalizer.
func matchesTitle(normalizedTitles []string, parsedTitle string, normalizer *util.StringNormalizer) bool {
	if len(normalizedTitles) == 0 {
		return false
	}
	normalizedParsedTitle := normalizer.Normalize(parsedTitle)
	for _, title := range normalizedTitles {
		// A short title must share a letter: any four letters are close to "기생충".
		if util.LevenshteinDistanceNormalized(normalizedParsedTitle, title) < min(5, utf8.RuneCountInString(title)) {
			return true
		}
	}
	return false
}

type indexerSearchQuery struct {
	indexer tznc.Indexer
	znabsearch.IndexerQuery
}

// matchReleases asks MatchLab once for each distinct title. The client bounds
// the requests in flight. Titles it cannot answer for are left out.
func matchReleases(ctx context.Context, titles []string) map[string]matchlab.Response {
	var mu sync.Mutex
	var wg sync.WaitGroup
	matches := make(map[string]matchlab.Response, len(titles))
	for _, title := range titles {
		wg.Go(func() {
			if match, err := matchlab.Default.Match(ctx, title); err == nil {
				mu.Lock()
				matches[title] = match
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return matches
}

var torrentFetchPool = pond.NewPool(20)

// awaitTorrentInfo is called before the found torrents are looked up in the
// torrent info store, so pending writes to it can complete first.
func GetStreamsFromIndexers(reqCtx context.Context, ctx *Ctx, stremType, stremId string, awaitTorrentInfo func()) ([]WrappedStream, []string, error) {
	if len(ctx.Indexers) == 0 {
		return []WrappedStream{}, []string{}, nil
	}

	log := ctx.Log

	queryMeta, nsid, err := znabsearch.GetQueryMeta(log, stremId)
	if err != nil {
		return nil, nil, err
	}

	sQueries := make([]indexerSearchQuery, 0, len(ctx.Indexers)*2)
	for _, indexer := range ctx.Indexers {
		queriesBySId, err := znabsearch.BuildQueriesForTorznab(indexer, znabsearch.QueryBuilderConfig{
			Meta: queryMeta,
			NSId: nsid,
		})
		if err != nil {
			log.Error("failed to create search query", "error", err, "indexer", indexer.GetId())
			continue
		}
		for _, queries := range queriesBySId {
			for _, query := range queries {
				sQueries = append(sQueries, indexerSearchQuery{indexer: indexer, IndexerQuery: query})
			}
		}
	}

	var wg sync.WaitGroup
	results := make([][]tznc.Torz, len(sQueries))
	errs := make([]error, len(sQueries))
	for i := range sQueries {
		wg.Add(1)
		go func(sq indexerSearchQuery, i int) {
			defer wg.Done()
			start := time.Now()
			results[i], errs[i] = sq.indexer.Search(reqCtx, sq.Query)
			if errs[i] == nil {
				log.Debug("indexer search completed", "indexer", sq.indexer.GetId(), "query", sq.Query.Encode(), "duration", time.Since(start).String(), "count", len(results[i]))
			} else {
				log.Error("indexer search failed", "error", errs[i], "indexer", sq.indexer.GetId(), "query", sq.Query.Encode(), "duration", time.Since(start).String())
			}
		}(sQueries[i], i)
	}
	wg.Wait()

	realErrs := []error{}
	for _, err := range errs {
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			realErrs = append(realErrs, err)
		}
	}
	if reqCtx.Err() != nil {
		log.Warn("indexer search timed out, returning partial results")
	} else if len(results) == 0 && len(realErrs) > 0 {
		return nil, nil, errors.Join(realErrs...)
	}

	seenSourceURL := util.NewSet[string]()
	torzFetchWg := torrentFetchPool.NewGroup()
	for _, items := range results {
		for i := range items {
			item := &items[i]
			if item.HasMissingData() && item.SourceLink != "" {
				if seenSourceURL.Has(item.SourceLink) {
					continue
				}
				seenSourceURL.Add(item.SourceLink)

				torzFetchWg.Submit(func() {
					if reqCtx.Err() != nil {
						return
					}
					err := item.EnsureMagnet(reqCtx)
					if err != nil {
						log.Warn("failed to ensure magnet link for torrent", "error", err)
					}
				})
			}
		}
	}
	err = torzFetchWg.Wait()
	if err != nil {
		log.Warn("errors occurred while fetching torrent magnets", "error", err)
	}

	hashSet := util.NewSet[string]()
	hashes := []string{}
	for _, items := range results {
		for i := range items {
			item := &items[i]
			if item.HasMissingData() {
				continue
			}
			if !hashSet.Has(item.Hash) {
				hashSet.Add(item.Hash)
				hashes = append(hashes, item.Hash)
			}
		}
	}

	awaitTorrentInfo()
	tInfoByHash, err := torrent_info.GetByHashes(hashes)
	if err != nil {
		return nil, nil, err
	}

	filesByHashes, err := torrent_stream.GetFilesByHashes(hashes)
	if err != nil {
		return nil, nil, err
	}

	strn := util.NewStringNormalizer()
	// Do not let the native parser reject an indexer result that MatchLab
	// would recognize; it only steps in when MatchLab cannot answer. Cache
	// repeated titles within this request.
	parsedTitles := make(map[string]*ptt.Result)
	parseIndexerTitle := func(title string) (*ptt.Result, error) {
		if parsed, ok := parsedTitles[title]; ok {
			return parsed, nil
		}
		var parsed *ptt.Result
		var err error
		if matchlab.Enabled() {
			parsed, err = matchlab.Default.Parse(reqCtx, title)
		}
		if parsed == nil || err != nil {
			parsed, err = util.ParseTorrentTitle(title)
		}
		if err == nil {
			parsedTitles[title] = parsed
		}
		return parsed, err
	}
	normalizedTitles := make([]string, len(queryMeta.KnownTitles))
	for i, title := range queryMeta.KnownTitles {
		normalizedTitles[i] = strn.Normalize(title)
	}
	// MatchLab knows a release by any title and by running number, which the
	// title and season check below rejects ("One Piece - 1089").
	var matches map[string]matchlab.Response
	wanted := matchlab.Wanted{IMDbId: nsid.Id, Season: queryMeta.Season, Episode: queryMeta.Ep}
	if nsid.IsAnime {
		wanted.IMDbId, wanted.AniDBId, wanted.AniDBEpisode = queryMeta.IMDbId, nsid.Id, util.SafeParseInt(nsid.Episode, 0)
		if queryMeta.IsSeries && wanted.Episode == 0 && wanted.AniDBEpisode > 0 {
			// Without a season only the AniDB episode can be compared.
			wanted.IMDbId = ""
		}
	}
	if matchlab.Enabled() {
		titles := util.NewSet[string]()
		for i, items := range results {
			for j := range items {
				if !sQueries[i].IsExact && !items[j].HasMissingData() {
					titles.Add(items[j].Title)
				}
			}
		}
		matches = matchReleases(reqCtx, titles.ToSlice())
	}

	tInfosToUpsert := []torrent_info.TorrentItem{}
	wrappedStreams := []WrappedStream{}
	for i, items := range results {
		is_exact := sQueries[i].IsExact
		for i := range items {
			item := &items[i]
			if item.HasMissingData() {
				continue
			}
			if config.Feature.HasMLPremap() {
				rememberIndexerSourceLink(ctx.sourceScope, item.Hash, item.SourceLink)
			}

			var titlePttr *ptt.Result
			match, itemWanted := matches[item.Title], wanted
			if queryMeta.IMDbIdFromStremId && match.HasAnime() {
				// The AniDB id decides: IMDb can number seasons differently.
				itemWanted.IMDbId = ""
			}
			holds, known := match.Holds(itemWanted)
			if !is_exact && known && !holds {
				continue
			}
			if !is_exact && !known {
				pttr, err := parseIndexerTitle(item.Title)
				if err != nil {
					continue
				}
				titlePttr = pttr
				if !matchesTitle(normalizedTitles, pttr.Title, strn) {
					continue
				}
				if nsid.IsSeries() {
					if !slices.Contains(pttr.Seasons, queryMeta.Season) {
						continue
					}
					if len(pttr.Episodes) > 0 && !slices.Contains(pttr.Episodes, queryMeta.Ep) {
						continue
					}
				} else if queryMeta.Year > 0 {
					if pttr.Year != "" && pttr.Year != strconv.Itoa(queryMeta.Year) {
						continue
					}
				}
			}

			if tInfo, ok := tInfoByHash[item.Hash]; ok {
				var file *torrent_stream.File
				if files, ok := filesByHashes[item.Hash]; ok {
					if stremId != "" {
						file = torrent_stream.LargestMatchingVideo(files, stremId)
					}
				}
				fName := ""
				fIdx := -1
				fSize := int64(0)
				fVideoHash := ""
				if file != nil {
					fIdx = file.Idx
					fName = file.Name
					if file.Size > 0 {
						fSize = file.Size
					}
					fVideoHash = file.VideoHash
				} else if core.HasVideoExtension(tInfo.TorrentTitle) {
					fName = tInfo.TorrentTitle
				}

				pttr, err := tInfo.ToParsedResult()
				if err != nil {
					pttr, err = parseIndexerTitle(tInfo.TorrentTitle)
				}
				if err != nil {
					return nil, nil, err
				}

				if len(tInfo.TorrentTitle) < len(item.Title)/2 {
					tInfo := torrent_info.TorrentItem{
						Hash:         item.Hash,
						TorrentTitle: item.Title,
						Size:         item.Size,
						Indexer:      item.Indexer,
						Source:       torrent_info.TorrentInfoSourceIndexer,
						Seeders:      item.Seeders,
						Leechers:     item.Leechers,
						Private:      item.Private,
						Files:        item.Files,
					}
					tInfosToUpsert = append(tInfosToUpsert, tInfo)
				}

				data := &stremio_transformer.StreamExtractorResult{
					Hash:      tInfo.Hash,
					TTitle:    tInfo.TorrentTitle,
					Result:    pttr,
					Seeders:   item.Seeders,
					IsPrivate: tInfo.Private || item.Private,
					Indexer: stremio_transformer.StreamExtractorResultIndexer{
						ID:   item.Indexer,
						Name: jackett.GetIndexerName(item.Indexer),
					},
					Kind: stremio_transformer.StreamExtractorResultKindTorz,
					Addon: stremio_transformer.StreamExtractorResultAddon{
						Name: "Torz",
					},
					Category: stremType,
					File: stremio_transformer.StreamExtractorResultFile{
						Name: fName,
						Idx:  fIdx,
					},
				}
				if fSize > 0 {
					data.File.Size = util.ToSize(fSize)
				}
				wrappedStreams = append(wrappedStreams, WrappedStream{
					torrentLink: item.SourceLink,
					R:           data,
					Stream: &stremio.Stream{
						Name:        data.Addon.Name,
						Description: data.TTitle,
						InfoHash:    data.Hash,
						FileIndex:   fIdx,
						BehaviorHints: &stremio.StreamBehaviorHints{
							Filename:   data.File.Name,
							VideoSize:  fSize,
							BingeGroup: "torz:" + data.Hash,
							VideoHash:  fVideoHash,
						},
					},
				})

				continue
			}

			tInfo := torrent_info.TorrentItem{
				Hash:         item.Hash,
				TorrentTitle: item.Title,
				Size:         item.Size,
				Indexer:      item.Indexer,
				Source:       torrent_info.TorrentInfoSourceIndexer,
				Seeders:      item.Seeders,
				Leechers:     item.Leechers,
				Private:      item.Private,
				Files:        item.Files,
			}
			tInfosToUpsert = append(tInfosToUpsert, tInfo)

			pttr := titlePttr
			if pttr == nil {
				var err error
				pttr, err = parseIndexerTitle(tInfo.TorrentTitle)
				if err != nil {
					return nil, nil, err
				}
			}

			data := &stremio_transformer.StreamExtractorResult{
				Hash:      item.Hash,
				TTitle:    item.Title,
				Seeders:   item.Seeders,
				IsPrivate: item.Private,
				Result:    pttr,
				Indexer: stremio_transformer.StreamExtractorResultIndexer{
					ID:   item.Indexer,
					Name: jackett.GetIndexerName(item.Indexer),
				},
				Kind: stremio_transformer.StreamExtractorResultKindTorz,
				Addon: stremio_transformer.StreamExtractorResultAddon{
					Name: "Torz",
				},
				Category: stremType,
			}

			wrappedStream := WrappedStream{
				torrentLink: item.SourceLink,
				R:           data,
				Stream: &stremio.Stream{
					Name:        data.Addon.Name,
					Description: data.TTitle,
					InfoHash:    data.Hash,
					BehaviorHints: &stremio.StreamBehaviorHints{
						Filename:   data.File.Name,
						BingeGroup: "torz:" + data.Hash,
					},
				},
			}

			if len(item.Files) > 0 {
				var file *torrent_stream.File
				if files, ok := filesByHashes[item.Hash]; ok {
					if nsid.IsAnime {
						file = nsid.AnimeVideo(files)
					} else {
						file = torrent_stream.LargestMatchingVideo(files, stremId)
					}
				}
				if file != nil {
					data.File.Idx = file.Idx
					wrappedStream.Stream.FileIndex = file.Idx
					data.File.Name = file.Name
					if file.Size > 0 {
						data.File.Size = util.ToSize(file.Size)
						wrappedStream.Stream.BehaviorHints.VideoSize = file.Size
					}
					wrappedStream.Stream.BehaviorHints.VideoHash = file.VideoHash
				} else if core.HasVideoExtension(tInfo.TorrentTitle) {
					data.File.Name = tInfo.TorrentTitle
				}
			}

			wrappedStreams = append(wrappedStreams, wrappedStream)
		}
	}
	if len(tInfosToUpsert) > 0 {
		if config.Feature.HasMLPremap() {
			// Background refreshes must persist their results before completing.
			if err := torrent_info.Upsert(tInfosToUpsert, torrent_info.TorrentInfoCategoryUnknown, false); err != nil {
				return nil, nil, err
			}
		} else {
			// Preserve the original nonblocking import behavior for legacy requests.
			go torrent_info.Upsert(tInfosToUpsert, torrent_info.TorrentInfoCategoryUnknown, false)
		}
	}

	return wrappedStreams, hashes, nil
}

func GetStreamsForHashes(stremType, stremId string, hashes []string, nsid *torrent_stream.NormalizedStremId) ([]WrappedStream, error) {
	return getStreamsForHashes(stremType, stremId, hashes, nsid, false)
}

// getStreamsForHashes with showUnmatched also returns torrents whose known
// files hold no match for the request: packs with a partial file list. Their
// file is then picked by strem id at playback.
func getStreamsForHashes(stremType, stremId string, hashes []string, nsid *torrent_stream.NormalizedStremId, showUnmatched bool) ([]WrappedStream, error) {
	if !config.Feature.HasMLPremap() {
		return getStreamsForHashesLegacy(stremType, stremId, hashes, nsid)
	}
	tInfoByHash, err := torrent_info.GetByHashes(hashes)
	if err != nil {
		return nil, err
	}

	// Resolve only pre-matched stream files. Parsing whole season packs here
	// makes large series disproportionately expensive.
	idToMatch := stremId
	if nsid.IsAnime {
		idToMatch = nsid.Id + ":" + nsid.Episode
	}
	matchedFiles, err := torrent_stream.GetMatchingFilesByHashes(hashes, idToMatch, nsid.IMDBSId)
	if err != nil {
		return nil, err
	}
	// A regular series episode hides every unmatched torrent with known
	// files. Both checks run only for torrents without a matched file.
	needsFilePresence := !nsid.IsAnime && nsid.IsSeries() && nsid.Episode != ""
	// Other requests hide an unmatched torrent whose known files hold no
	// video; an anime episode also hides a mapped multi-video torrent.
	filePresence := map[string]bool{}
	unmatched := make([]string, 0, len(hashes))
	for _, hash := range hashes {
		if _, ok := matchedFiles[hash]; !ok {
			unmatched = append(unmatched, hash)
		}
	}
	if showUnmatched {
		// Keep every torrent: filePresence stays empty.
	} else if needsFilePresence {
		filePresence, err = torrent_stream.GetHashesWithFiles(unmatched)
	} else {
		filePresence, err = torrent_info.GetUnplayableHashes(unmatched, nsid.IsAnime && nsid.Episode != "")
	}
	if err != nil {
		return nil, err
	}

	wrappedStreams := make([]WrappedStream, 0, len(hashes))
	for _, hash := range hashes {
		tInfo, ok := tInfoByHash[hash]
		if !ok {
			continue
		}

		var file *torrent_stream.File
		if match, ok := matchedFiles[hash]; ok {
			file = &match
		} else if filePresence[hash] {
			// Files exist, but none can serve this request yet.
			// Never guess the episode synchronously from a season pack.
			log.Trace("skipping torrent: awaiting matching file mapping", "hash", tInfo.Hash, "sid", stremId)
			continue
		}

		pttr, err := tInfo.ToParsedResult()
		if err != nil {
			return nil, err
		}
		data := &stremio_transformer.StreamExtractorResult{
			Hash:      tInfo.Hash,
			TTitle:    tInfo.TorrentTitle,
			Result:    pttr,
			Seeders:   tInfo.Seeders,
			IsPrivate: tInfo.Private,
			Indexer: stremio_transformer.StreamExtractorResultIndexer{
				ID:   tInfo.Indexer,
				Name: jackett.GetIndexerName(tInfo.Indexer),
			},
			Addon: stremio_transformer.StreamExtractorResultAddon{
				Name: "Torz",
			},
			Kind:     stremio_transformer.StreamExtractorResultKindTorz,
			Category: stremType,
			File: stremio_transformer.StreamExtractorResultFile{
				Idx: -1,
			},
		}

		fSize := int64(0)
		fVideoHash := ""
		if file != nil {
			data.File.Idx = file.Idx
			data.File.Name = file.Name
			if file.Size > 0 {
				fSize = file.Size
				data.File.Size = util.ToSize(fSize)
			}
			fVideoHash = file.VideoHash

			stremio_transformer.ApplyMediaInfo(data, file.MediaInfo)
		} else if core.HasVideoExtension(tInfo.TorrentTitle) {
			data.File.Name = tInfo.TorrentTitle
		}

		wrappedStreams = append(wrappedStreams, WrappedStream{
			R: data,
			Stream: &stremio.Stream{
				Name:        data.Addon.Name,
				Description: data.TTitle,
				InfoHash:    data.Hash,
				FileIndex:   data.File.Idx,
				BehaviorHints: &stremio.StreamBehaviorHints{
					Filename:   data.File.Name,
					VideoSize:  fSize,
					BingeGroup: "torz:" + data.Hash,
					VideoHash:  fVideoHash,
				},
			},
		})
	}
	return wrappedStreams, nil
}

func handleStream(w http.ResponseWriter, r *http.Request) {
	if !config.Feature.HasMLPremap() {
		handleStreamLegacy(w, r)
		return
	}
	if !IsMethod(r, http.MethodGet) {
		shared.ErrorMethodNotAllowed(r).Send(w, r)
		return
	}

	ud, err := getUserData(r)
	if err != nil {
		SendError(w, r, err)
		return
	}

	ctx, err := ud.GetRequestContext(r)
	if err != nil {
		shared.ErrorBadRequest(r, "failed to get request context: "+err.Error()).Send(w, r)
		return
	}

	contentType := r.PathValue("contentType")
	id := stremio_shared.GetPathValue(r, "id")

	isImdbId := strings.HasPrefix(id, "tt")
	isKitsuId := strings.HasPrefix(id, "kitsu:")
	isMALId := strings.HasPrefix(id, "mal:")
	isAnime := isKitsuId || isMALId

	if isImdbId {
		if contentType != string(stremio.ContentTypeMovie) && contentType != string(stremio.ContentTypeSeries) {
			shared.ErrorBadRequest(r, "unsupported type: "+contentType).Send(w, r)
			return
		}
	} else if isAnime {
		if contentType != string(stremio.ContentTypeMovie) && contentType != string(stremio.ContentTypeSeries) && contentType != "anime" {
			shared.ErrorBadRequest(r, "unsupported type: "+contentType).Send(w, r)
			return
		}
	} else {
		shared.ErrorBadRequest(r, "unsupported id: "+id).Send(w, r)
		return
	}

	filter, filter_err := ud.GetFilter()
	if filter_err != nil {
		log.Warn("failed to parse filter expression", "error", filter_err)
		shared.ErrorBadRequest(r, "invalid filter expression: "+filter_err.Error()).Send(w, r)
		return
	}

	eud := ud.GetEncoded()

	// Queue external peer/indexer refresh work and read only already stored
	// torrent mappings. Fresh results become visible on the next request.
	nsid, err := torrent_stream.NormalizeStreamId(id)
	if err != nil {
		if errors.Is(err, torrent_stream.ErrUnsupportedStremId) {
			shared.ErrorBadRequest(r, "unsupported strem id: "+id).Send(w, r)
			return
		}
		log.Error("failed to normalize strem id", "error", err, "id", id)
		shared.ErrorInternalServerError(r, "failed to normalize strem id").WithCause(err).Send(w, r)
		return
	}

	ctx.sourceScope = eud
	buddy.QueuePullTorrentsByStremId(nsid.ToClean())
	torznab_indexer_syncinfo.QueueJob(nsid.String())
	queueIndexerRefresh(ctx, contentType, id, eud)

	hashes, err := torrent_info.ListHashesByStremIdFast(id)
	if err != nil {
		SendError(w, r, err)
		return
	}

	wrappedStreams, err := GetStreamsForHashes(contentType, id, hashes, nsid)
	if err != nil {
		SendError(w, r, err)
		return
	}
	for i := range wrappedStreams {
		if wrappedStreams[i].R.IsPrivate {
			wrappedStreams[i].torrentLink = getIndexerSourceLink(eud, wrappedStreams[i].R.Hash)
		}
	}

	isP2P := ud.IsP2P()
	if isP2P {
		hidePrivateSeeders(wrappedStreams)
	}

	// Keep the fast database-only torrent lookup, but do not return streams
	// while the debrid cache state is still unknown. Only check torrents that
	// survived the user's filters, and only check each hash once.
	wrappedStreams = filterStreams(wrappedStreams, filter)

	var isCachedByHash map[string]string
	var hasErrByStoreCode map[string]struct{}
	if !isP2P {
		visibleHashes := debridCandidateHashes(wrappedStreams)
		queuePackRefresh(ctx, ud, contentType, id, nsid, eud)
		if len(visibleHashes) > 0 {
			availability, err := awaitDebridAvailability(func() debridAvailability {
				// Only the cached status is rendered: skip loading file lists.
				result := ud.CheckMagnet(&store.CheckMagnetParams{
					Magnets:    visibleHashes,
					ClientIP:   ctx.ClientIP,
					SId:        id,
					StatusOnly: true,
				}, ctx.Log)
				return debridAvailability{
					ByHash:       result.ByHash,
					FailedStores: result.HasErrByStoreCode,
					Err:          result.Err,
					HasErr:       result.HasErr,
				}
			})
			if err != nil {
				SendError(w, r, err)
				return
			}
			isCachedByHash = availability.ByHash
			hasErrByStoreCode = availability.FailedStores
		}
		if !ud.CachedOnly {
			// Uncached packs found by the background pack refresh.
			packStreams := getUncachedPackStreams(eud, nsid, visibleHashes, isCachedByHash)
			for i := range packStreams {
				if packStreams[i].R.IsPrivate {
					packStreams[i].torrentLink = getIndexerSourceLink(eud, packStreams[i].R.Hash)
				}
			}
			wrappedStreams = append(wrappedStreams, filterStreams(packStreams, filter)...)
		}
	}

	stremio_transformer.SortStreams(wrappedStreams, ud.Sort)

	streamBaseUrl := ExtractRequestBaseURL(r).JoinPath("/stremio/torz", eud, "_/strem", id)

	cachedStreams := []stremio.Stream{}
	uncachedStreams := []stremio.Stream{}
	for _, wStream := range wrappedStreams {
		hash := wStream.R.Hash
		if isP2P {
			if wStream.FileIndex == -1 {
				// 0 is left out of the JSON: Stremio then finds the file itself,
				// by season and episode.
				wStream.FileIndex = 0
			}

			wStream.R.Store.Code = "P2P"
			wStream.R.Store.Name = "P2P"
			stream, err := streamTemplate.Execute(wStream.Stream, wStream.R)
			if err != nil {
				SendError(w, r, err)
				return
			}
			uncachedStreams = append(uncachedStreams, *stream)
		} else if storeCode, isCached := isCachedByHash[hash]; isCached && storeCode != "" {
			storeName := store.StoreCode(strings.ToLower(storeCode)).Name()
			wStream.R.Store.Code = storeCode
			wStream.R.Store.Name = string(storeName)
			wStream.R.Store.IsCached = true
			wStream.R.Store.IsProxied = ctx.IsProxyAuthorized && config.StoreContentProxy.IsEnabled(string(storeName))
			stream, err := streamTemplate.Execute(wStream.Stream, wStream.R)
			if err != nil {
				SendError(w, r, err)
				return
			}
			identifier := hash
			steamUrl := streamBaseUrl.JoinPath(strings.ToLower(storeCode), identifier, strconv.Itoa(wStream.R.File.Idx), "/")
			if wStream.R.File.Name != "" {
				steamUrl = steamUrl.JoinPath(url.PathEscape(wStream.R.File.Name))
			}
			stream.URL = steamUrl.String()
			stream.InfoHash = ""
			stream.FileIndex = 0
			cachedStreams = append(cachedStreams, *stream)
		} else if !ud.CachedOnly {
			stores := ud.GetStores()
			var descriptionMemo stremio_transformer.StreamTemplateDescriptionMemo
			for i := range stores {
				s := &stores[i]
				storeName := s.Store.GetName()
				storeCode := storeName.Code()
				if _, hasErr := hasErrByStoreCode[strings.ToUpper(string(storeCode))]; hasErr || storeCode == store.StoreCodeEasyDebrid {
					continue
				}
				if wStream.R.IsPrivate && (!ud.IncludeUncachedPrivate || wStream.torrentLink == "" || storeCode != store.StoreCodeTorBox) {
					continue
				}

				origStream := *wStream.Stream
				wStream.R.Store.Code = strings.ToUpper(string(storeCode))
				wStream.R.Store.Name = string(storeName)
				wStream.R.Store.IsProxied = ctx.IsProxyAuthorized && config.StoreContentProxy.IsEnabled(string(storeName))
				stream, err := streamTemplateForStores.Execute(&origStream, wStream.R, &descriptionMemo)
				if err != nil {
					SendError(w, r, err)
					return
				}

				identifier := hash
				if wStream.R.IsPrivate {
					identifier += "-" + util.Base64Encode(wStream.torrentLink)
				}
				steamUrl := streamBaseUrl.JoinPath(string(storeCode), identifier, strconv.Itoa(wStream.R.File.Idx), "/")
				if wStream.R.File.Name != "" {
					steamUrl = steamUrl.JoinPath(url.PathEscape(wStream.R.File.Name))
				}
				stream.URL = steamUrl.String()
				stream.InfoHash = ""
				stream.FileIndex = 0
				uncachedStreams = append(uncachedStreams, *stream)
			}
		}
	}

	streams := make([]stremio.Stream, len(cachedStreams)+len(uncachedStreams))
	idx := 0
	for i := range cachedStreams {
		streams[idx] = cachedStreams[i]
		idx++
	}
	for i := range uncachedStreams {
		streams[idx] = uncachedStreams[i]
		idx++
	}

	SendResponse(w, r, 200, &stremio.StreamHandlerResponse{
		Streams: streams,
	})
}

// hidePrivateSeeders applies the Torznab feed's rule: private tracker peer counts
// must not be exposed. Call it before filtering, as filters can read the count.
func hidePrivateSeeders(streams []WrappedStream) {
	for i := range streams {
		if streams[i].R.IsPrivate {
			streams[i].R.Seeders = 0
		}
	}
}

func filterStreams(streams []WrappedStream, filter *stremio_transformer.StreamFilter) []WrappedStream {
	if filter == nil || filter.IsEmpty() {
		return streams
	}
	result := make([]WrappedStream, 0, len(streams))
	for i := range streams {
		stream := &streams[i]
		if stream.R == nil || filter.Match(stream.R) {
			result = append(result, *stream)
		}
	}
	return result
}
