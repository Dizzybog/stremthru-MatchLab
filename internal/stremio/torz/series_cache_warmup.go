package stremio_torz

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MunifTanjim/stremthru/internal/cache"
	"github.com/MunifTanjim/stremthru/internal/config"
	"github.com/MunifTanjim/stremthru/internal/torrent_info"
	torrent_stream "github.com/MunifTanjim/stremthru/internal/torrent_stream"
	"github.com/MunifTanjim/stremthru/internal/util"
	"github.com/MunifTanjim/stremthru/store"
)

// A stream request only checks the debrid cache for the requested episode.
// Afterwards, check every other torrent of the same series in the background,
// so the next episode's cache state is already in magnet_cache. Hashes that
// magnet_cache holds fresh cost no provider call.
const (
	seriesWarmupChunkSize = 100
	seriesWarmupMaxHashes = 5000
	seriesWarmupPause     = time.Second
)

type seriesWarmupJob struct {
	key      string
	ctx      *Ctx
	ud       *UserData
	seriesId string
	skip     []string
}

var seriesWarmupJobs = make(chan seriesWarmupJob, 32)
var seriesWarmupLock sync.Mutex
var pendingSeriesWarmup = make(map[string]bool)
var recentSeriesWarmup = cache.NewLRUCache[bool](&cache.CacheConfig{
	Name:     "stremio:torz:series_cache_warmup",
	Lifetime: 30 * time.Minute,
	MaxSize:  4096,
})

func init() {
	if !config.Feature.HasMLPremap() {
		return
	}
	// One worker: this is background work and must not compete with the
	// synchronous checks of stream requests for the provider's rate limit.
	go func() {
		for job := range seriesWarmupJobs {
			runSeriesWarmup(job)
		}
	}()
}

func runSeriesWarmup(job seriesWarmupJob) {
	defer func() {
		_ = recentSeriesWarmup.Add(job.key, true)
		seriesWarmupLock.Lock()
		delete(pendingSeriesWarmup, job.key)
		seriesWarmupLock.Unlock()
	}()
	hashes, err := torrent_info.ListHashesByStremId(job.seriesId)
	if err != nil {
		job.ctx.Log.Warn("series cache warmup: failed to list hashes", "error", err, "sid", job.seriesId)
		return
	}
	checked := warmSeriesCache(hashes, job.skip, func(chunk []string) {
		// No SId: these hashes belong to other episodes of the series.
		job.ud.CheckMagnet(&store.CheckMagnetParams{
			Magnets:    chunk,
			ClientIP:   job.ctx.ClientIP,
			StatusOnly: true,
		}, job.ctx.Log)
	}, seriesWarmupPause)
	job.ctx.Log.Debug("series cache warmup completed", "sid", job.seriesId, "count", checked)
}

// warmSeriesCache checks every hash not in skip, in chunks, and returns how
// many hashes it checked.
func warmSeriesCache(hashes, skip []string, check func([]string), pause time.Duration) int {
	seen := make(map[string]struct{}, len(hashes)+len(skip))
	for _, hash := range skip {
		seen[strings.ToLower(hash)] = struct{}{}
	}
	todo := make([]string, 0, len(hashes))
	for _, hash := range hashes {
		key := strings.ToLower(hash)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		todo = append(todo, hash)
	}
	if len(todo) > seriesWarmupMaxHashes {
		todo = todo[:seriesWarmupMaxHashes]
	}
	first := true
	for chunk := range slices.Chunk(todo, seriesWarmupChunkSize) {
		if !first {
			time.Sleep(pause)
		}
		first = false
		check(chunk)
	}
	return len(todo)
}

// queueSeriesCacheWarmup never delays the stream response. It runs at most
// once per user configuration and series every 30 minutes.
func queueSeriesCacheWarmup(ctx *Ctx, ud *UserData, nsid *torrent_stream.NormalizedStremId, userScope string, checked []string) {
	if nsid == nil || !nsid.IsSeries() {
		return
	}
	seriesId := nsid.ToClean()
	if seriesId == "" {
		return
	}
	key := util.MD5Hash(userScope + "|" + seriesId)
	var recent bool
	if recentSeriesWarmup.Get(key, &recent) && recent {
		return
	}
	seriesWarmupLock.Lock()
	defer seriesWarmupLock.Unlock()
	if pendingSeriesWarmup[key] {
		return
	}
	pendingSeriesWarmup[key] = true
	select {
	case seriesWarmupJobs <- seriesWarmupJob{key: key, ctx: ctx, ud: ud, seriesId: seriesId, skip: checked}:
	default:
		delete(pendingSeriesWarmup, key)
		ctx.Log.Debug("series cache warmup queue is full", "sid", seriesId)
	}
}
