package stremio_torz

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MunifTanjim/stremthru/core"
	"github.com/MunifTanjim/stremthru/internal/cache"
	"github.com/MunifTanjim/stremthru/internal/config"
	"github.com/MunifTanjim/stremthru/internal/magnet_cache"
	"github.com/MunifTanjim/stremthru/internal/torrent_info"
	torrent_stream "github.com/MunifTanjim/stremthru/internal/torrent_stream"
	"github.com/MunifTanjim/stremthru/internal/util"
	"github.com/MunifTanjim/stremthru/store"
)

// A stream request only checks the debrid cache for the requested episode.
// Afterwards, check every other torrent of the same series in the background,
// so the next episode's cache state and the full file list of every cached
// torrent are stored (magnet_cache and torrent_stream). Hashes that
// magnet_cache holds fresh cost no provider call, and torrents already known
// as cached with their files listed are never checked again by the warmup.
const (
	seriesWarmupChunkSize    = 100
	seriesWarmupMaxHashes    = 5000
	seriesWarmupPause        = time.Second
	seriesWarmupDefaultRetry = time.Minute
)

// A 429 from a debrid service pauses the warmup for that account until the
// service's Retry-After has passed.
var seriesWarmupBackoffLock sync.Mutex
var seriesWarmupBackoffUntil = map[string]time.Time{}

func seriesWarmupAccountKey(storeCode store.StoreCode, token string) string {
	return string(storeCode) + "|" + util.MD5Hash(token)
}

func seriesWarmupBackedOff(ud *UserData) bool {
	seriesWarmupBackoffLock.Lock()
	defer seriesWarmupBackoffLock.Unlock()
	for _, s := range ud.GetStores() {
		if s.Store == nil {
			continue
		}
		if time.Now().Before(seriesWarmupBackoffUntil[seriesWarmupAccountKey(s.Store.GetName().Code(), s.AuthToken)]) {
			return true
		}
	}
	return false
}

// seriesWarmupRetryAfter returns how long to wait when err is a 429.
func seriesWarmupRetryAfter(err error) (time.Duration, bool) {
	var uerr *core.UpstreamError
	if !errors.As(err, &uerr) || uerr.Code != core.ErrorCodeTooManyRequests {
		return 0, false
	}
	if seconds, perr := strconv.Atoi(strings.TrimSpace(uerr.RetryAfter)); perr == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second, true
	}
	return seriesWarmupDefaultRetry, true
}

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
	completed := false
	defer func() {
		// A warmup stopped by a 429 runs again on the next stream request.
		if completed {
			_ = recentSeriesWarmup.Add(job.key, true)
		}
		seriesWarmupLock.Lock()
		delete(pendingSeriesWarmup, job.key)
		seriesWarmupLock.Unlock()
	}()
	if seriesWarmupBackedOff(job.ud) {
		return
	}
	hashes, err := torrent_info.ListHashesByStremId(job.seriesId)
	if err != nil {
		job.ctx.Log.Warn("series cache warmup: failed to list hashes", "error", err, "sid", job.seriesId)
		return
	}
	known := func(hashes []string) map[string]bool {
		known, err := cachedWithFiles(job.ud, hashes)
		if err != nil {
			job.ctx.Log.Warn("series cache warmup: failed to read known hashes", "error", err, "sid", job.seriesId)
		}
		return known
	}
	stores := job.ud.GetStores()
	checked, completed := warmSeriesCache(hashes, job.skip, known, func(chunk []string) bool {
		// No SId: these hashes belong to other episodes of the series.
		// StatusOnly false: a cached torrent gets its whole file list stored.
		res := job.ud.CheckMagnet(&store.CheckMagnetParams{
			Magnets:  chunk,
			ClientIP: job.ctx.ClientIP,
		}, job.ctx.Log)
		limited := false
		for i, err := range res.Err {
			wait, ok := seriesWarmupRetryAfter(err)
			if !ok || i >= len(stores) || stores[i].Store == nil {
				continue
			}
			limited = true
			key := seriesWarmupAccountKey(stores[i].Store.GetName().Code(), stores[i].AuthToken)
			seriesWarmupBackoffLock.Lock()
			seriesWarmupBackoffUntil[key] = time.Now().Add(wait)
			seriesWarmupBackoffLock.Unlock()
			job.ctx.Log.Info("series cache warmup: rate limited", "store.name", stores[i].Store.GetName(), "retry_after", wait)
		}
		return !limited
	}, seriesWarmupPause)
	job.ctx.Log.Debug("series cache warmup finished", "sid", job.seriesId, "count", checked, "completed", completed)
}

// cachedWithFiles returns the hashes that one of the user's debrid services
// has reported as cached and whose file list is stored in torrent_stream.
// Staleness is ignored on purpose: a listed cached torrent needs no recheck
// by the warmup; the episode request still checks its own hashes.
func cachedWithFiles(ud *UserData, hashes []string) (map[string]bool, error) {
	cached := []string{}
	seen := map[string]bool{}
	for _, s := range ud.GetStores() {
		if s.Store == nil {
			continue
		}
		mcs, err := magnet_cache.GetStatusByHashes(s.Store.GetName().Code(), hashes, "")
		if err != nil {
			return nil, err
		}
		for _, mc := range mcs {
			if mc.IsCached && !seen[mc.Hash] {
				seen[mc.Hash] = true
				cached = append(cached, mc.Hash)
			}
		}
	}
	return torrent_stream.GetHashesWithFiles(cached)
}

// warmSeriesCache checks every hash that is not in skip and not known as
// cached with files, in chunks. check returns false to stop (rate limited).
// It returns how many hashes it checked and whether it finished.
func warmSeriesCache(hashes, skip []string, known func([]string) map[string]bool, check func([]string) bool, pause time.Duration) (int, bool) {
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
		todo = append(todo, key)
	}
	if done := known(todo); len(done) > 0 {
		todo = slices.DeleteFunc(todo, func(hash string) bool { return done[hash] })
	}
	if len(todo) > seriesWarmupMaxHashes {
		todo = todo[:seriesWarmupMaxHashes]
	}
	count := 0
	for chunk := range slices.Chunk(todo, seriesWarmupChunkSize) {
		if count > 0 {
			time.Sleep(pause)
		}
		count += len(chunk)
		if !check(chunk) {
			return count, false
		}
	}
	return count, true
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
