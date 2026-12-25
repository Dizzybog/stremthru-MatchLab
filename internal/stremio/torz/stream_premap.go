package stremio_torz

import (
	"errors"
	"net/http"

	"github.com/MunifTanjim/stremthru/internal/buddy"
	"github.com/MunifTanjim/stremthru/internal/shared"
	stremio_transformer "github.com/MunifTanjim/stremthru/internal/stremio/transformer"
	"github.com/MunifTanjim/stremthru/internal/torrent_info"
	"github.com/MunifTanjim/stremthru/internal/torrent_stream"
	torznab_indexer_syncinfo "github.com/MunifTanjim/stremthru/internal/torznab/indexer/syncinfo"
	"github.com/MunifTanjim/stremthru/store"
)

// getPremappedFiles returns, per torrent, the file MatchLab mapped to the
// request, and the torrents to hide because no known file can serve it. It
// never parses file names: for season packs that is too slow in a request.
func getPremappedFiles(
	stremId string, hashes []string, nsid *torrent_stream.NormalizedStremId, showUnmatched bool,
) (matched map[string]torrent_stream.File, hidden map[string]bool, err error) {
	idToMatch := stremId
	if nsid.IsAnime {
		idToMatch = nsid.Id + ":" + nsid.Episode
	}
	matched, err = torrent_stream.GetMatchingFilesByHashes(hashes, idToMatch)
	if err != nil || showUnmatched {
		return matched, nil, err
	}
	unmatched := make([]string, 0, len(hashes))
	for _, hash := range hashes {
		if _, ok := matched[hash]; !ok {
			unmatched = append(unmatched, hash)
		}
	}
	if !nsid.IsAnime && nsid.IsSeries() && nsid.Episode != "" {
		// A series episode hides every unmatched torrent with known files.
		hidden, err = torrent_stream.GetHashesWithFiles(unmatched)
	} else {
		// Other requests hide an unmatched torrent whose known files hold no
		// video; an anime episode also hides a mapped multi-video torrent.
		hidden, err = torrent_info.GetUnplayableHashes(unmatched, nsid.IsAnime && nsid.Episode != "")
	}
	return matched, hidden, err
}

// handlePremappedStream answers from stored torrents and file matches. Peer
// and indexer refreshes are queued: their results show on the next request.
func handlePremappedStream(
	w http.ResponseWriter, r *http.Request, ctx *Ctx, ud *UserData,
	contentType, id, eud string, filter *stremio_transformer.StreamFilter,
) {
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
	setTorrentLinks(eud, wrappedStreams)
	// Only the torrents left by the user's filters need a cache check.
	wrappedStreams = filterStreams(wrappedStreams, filter)

	var isCachedByHash map[string]string
	var hasErrByStoreCode map[string]struct{}
	if !ud.IsP2P() {
		visibleHashes := debridCandidateHashes(wrappedStreams)
		queuePackRefresh(ctx, ud, contentType, id, nsid, eud)
		if len(visibleHashes) > 0 {
			res := ud.CheckMagnet(&store.CheckMagnetParams{
				Magnets:  visibleHashes,
				ClientIP: ctx.ClientIP,
				SId:      id,
			}, ctx.Log)
			// Without any answer the cache state is unknown, not "uncached".
			if res.HasErr && len(res.ByHash) == 0 {
				SendError(w, r, errors.Join(res.Err...))
				return
			}
			isCachedByHash = res.ByHash
			hasErrByStoreCode = res.HasErrByStoreCode
		}
		if !ud.CachedOnly {
			// Uncached packs found by the background pack refresh.
			packStreams := getUncachedPackStreams(eud, nsid, visibleHashes, isCachedByHash)
			setTorrentLinks(eud, packStreams)
			wrappedStreams = append(wrappedStreams, filterStreams(packStreams, filter)...)
		}
	}

	sendStreams(w, r, ctx, ud, id, eud, wrappedStreams, isCachedByHash, hasErrByStoreCode)
}

func setTorrentLinks(userScope string, streams []WrappedStream) {
	for i := range streams {
		if streams[i].R.IsPrivate {
			streams[i].torrentLink = getIndexerSourceLink(userScope, streams[i].R.Hash)
		}
	}
}
