package stremio_torz

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MunifTanjim/stremthru/internal/anime"
	"github.com/MunifTanjim/stremthru/internal/cache"
	"github.com/MunifTanjim/stremthru/internal/config"
	"github.com/MunifTanjim/stremthru/internal/torrent_info"
	"github.com/MunifTanjim/stremthru/internal/torrent_stream"
	"github.com/MunifTanjim/stremthru/internal/util"
	"github.com/MunifTanjim/stremthru/store"
)

// Packs without a full file list (season packs, unknown season) are checked
// in the background, so a stream request only checks the episode's own
// torrents. A cached pack gets its files stored and mapped by MatchLab, and a
// later request shows it with the episode's file. An uncached season pack is
// kept here, and later requests show it as an uncached stream. An uncached
// torrent with an unknown season is checked but not shown, except for anime,
// whose releases often carry only an absolute episode number. Movies and
// AniDB ids never reach this refresh.
const packRefreshInterval = 10 * time.Minute

type packRefreshJob struct {
	key         string
	ctx         *Ctx
	ud          *UserData
	contentType string
	streamId    string
	nsid        *torrent_stream.NormalizedStremId
}

var packRefreshJobs = make(chan packRefreshJob, 64)
var packRefreshLock sync.Mutex
var pendingPackRefresh = make(map[string]bool)

// recentPackRefresh is set after every run, failed ones included, so a
// failing debrid service (for example a 429) is not asked again on every
// request.
var recentPackRefresh = cache.NewLRUCache[bool](&cache.CacheConfig{
	Name:     "stremio:torz:pack_refresh",
	Lifetime: packRefreshInterval,
	MaxSize:  1024,
})

// uncachedPackStreams holds, per user configuration and series season, the
// streams of packs that no debrid service reported as cached. It outlives a
// refresh interval, so a failed refresh keeps showing the previous result.
// Each entry holds up to 100 streams: keep MaxSize small.
var uncachedPackStreams = cache.NewLRUCache[[]WrappedStream](&cache.CacheConfig{
	Name:     "stremio:torz:uncached_pack_streams",
	Lifetime: 3 * packRefreshInterval,
	MaxSize:  256,
})

func init() {
	if !config.Feature.HasMLPremap() {
		return
	}
	for range 2 {
		go func() {
			for job := range packRefreshJobs {
				runPackRefresh(job)
			}
		}()
	}
}

// packRefreshKey is per season: its episodes share the same packs.
func packRefreshKey(userScope string, nsid *torrent_stream.NormalizedStremId) string {
	return util.MD5Hash(userScope + "|" + nsid.Id + ":" + nsid.Season)
}

// runPackRefresh checks the season's packs with the user's debrid services and
// stores the streams of the uncached ones.
func runPackRefresh(job packRefreshJob) {
	defer func() {
		_ = recentPackRefresh.Add(job.key, true)
		packRefreshLock.Lock()
		delete(pendingPackRefresh, job.key)
		packRefreshLock.Unlock()
	}()
	storeCodes := []string{}
	for _, s := range job.ud.GetStores() {
		if s.Store != nil {
			storeCodes = append(storeCodes, string(s.Store.GetName().Code()))
		}
	}
	packs, err := torrent_info.ListUnlistedPackHashesByStremId(job.streamId, storeCodes)
	if err != nil {
		job.ctx.Log.Warn("pack refresh: failed to list packs", "error", err, "sid", job.streamId)
		return
	}
	streams := []WrappedStream{}
	if len(packs) > 0 {
		res := job.ud.CheckMagnet(&store.CheckMagnetParams{
			Magnets:    packs,
			ClientIP:   job.ctx.ClientIP,
			SId:        job.streamId,
			StatusOnly: true,
		}, job.ctx.Log)
		if res.HasErr {
			// Unknown cache state: keep the previous result.
			return
		}
		if uncached := uncachedPackHashes(packs, nil, res.ByHash); len(uncached) > 0 {
			// No file is mapped yet: playback picks the episode's file.
			streams, err = getStreamsForHashes(job.contentType, job.streamId, uncached, job.nsid, true)
			if err != nil {
				job.ctx.Log.Warn("pack refresh: failed to build streams", "error", err, "sid", job.streamId)
				return
			}
			isAnime, err := anime.IsAnimeIMDBId(job.nsid.Id)
			if err != nil {
				job.ctx.Log.Warn("pack refresh: failed to check anime id", "error", err, "sid", job.streamId)
			}
			if !isAnime {
				streams = withKnownSeason(streams)
			}
		}
	}
	_ = uncachedPackStreams.Add(job.key, streams)
	job.ctx.Log.Debug("pack refresh completed", "sid", job.streamId, "packs", len(packs), "uncached", len(streams))
}

// queuePackRefresh never delays the stream response. It runs at most once
// per user configuration and series season every packRefreshInterval.
func queuePackRefresh(ctx *Ctx, ud *UserData, contentType, streamId string, nsid *torrent_stream.NormalizedStremId, userScope string) {
	if nsid == nil || nsid.IsAnime || nsid.Season == "" || nsid.Episode == "" {
		return
	}
	key := packRefreshKey(userScope, nsid)
	var recent bool
	if recentPackRefresh.Get(key, &recent) && recent {
		return
	}
	packRefreshLock.Lock()
	defer packRefreshLock.Unlock()
	if pendingPackRefresh[key] {
		return
	}
	pendingPackRefresh[key] = true
	select {
	case packRefreshJobs <- packRefreshJob{key: key, ctx: ctx, ud: ud, contentType: contentType, streamId: streamId, nsid: nsid}:
	default:
		delete(pendingPackRefresh, key)
		ctx.Log.Debug("pack refresh queue is full", "sid", streamId)
	}
}

// getUncachedPackStreams returns copies of the stored uncached pack streams,
// leaving out the hashes already shown and those now cached. Rendering
// changes a stream's fields, so shared entries must not be handed out.
func getUncachedPackStreams(userScope string, nsid *torrent_stream.NormalizedStremId, shown []string, isCachedByHash map[string]string) []WrappedStream {
	if nsid == nil || nsid.IsAnime || nsid.Season == "" || nsid.Episode == "" {
		return nil
	}
	var stored []WrappedStream
	if !uncachedPackStreams.Get(packRefreshKey(userScope, nsid), &stored) {
		return nil
	}
	return copyPackStreams(stored, shown, isCachedByHash)
}

// copyPackStreams copies the stored streams that are neither shown nor cached.
func copyPackStreams(stored []WrappedStream, shown []string, isCachedByHash map[string]string) []WrappedStream {
	skip := make(map[string]struct{}, len(shown))
	for _, hash := range shown {
		skip[strings.ToLower(hash)] = struct{}{}
	}
	result := make([]WrappedStream, 0, len(stored))
	for _, s := range stored {
		if s.R == nil || s.Stream == nil {
			continue
		}
		key := strings.ToLower(s.R.Hash)
		if _, ok := skip[key]; ok || isCachedByHash[key] != "" || isCachedByHash[s.R.Hash] != "" {
			continue
		}
		skip[key] = struct{}{}
		stream, r := *s.Stream, *s.R
		result = append(result, WrappedStream{Stream: &stream, R: &r})
	}
	return result
}

// withKnownSeason keeps the streams of torrents with a known season: an
// uncached torrent with an unknown season is too likely to miss the episode.
func withKnownSeason(streams []WrappedStream) []WrappedStream {
	return slices.DeleteFunc(streams, func(s WrappedStream) bool {
		return s.R == nil || s.R.Result == nil || len(s.R.Seasons) == 0
	})
}
