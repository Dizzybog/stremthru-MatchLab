package worker

import (
	"errors"
	"sync"
	"time"

	"github.com/MunifTanjim/stremthru/internal/db"
	"github.com/MunifTanjim/stremthru/internal/job_log"
	"github.com/MunifTanjim/stremthru/internal/kv"
	"github.com/MunifTanjim/stremthru/internal/logger"
	"github.com/MunifTanjim/stremthru/internal/torrent_info"
	"github.com/google/uuid"
)

// The job and settings keep their first name, so earlier runs and settings stay.
const torrentPurgeJobName = "purge-non-video"
const torrentPurgeJobTTL = 7 * 24 * time.Hour
const torrentPurgeDailyInterval = 24 * time.Hour

// torrentPurgeCursorOverlap is how far before the last run's start a daily
// run begins, so writes whose transaction started before it are not missed.
const torrentPurgeCursorOverlap = time.Hour

var ErrTorrentPurgeInProgress = errors.New("a torrent purge is already running")
var ErrTorrentPurgeNothingSelected = errors.New("no purge filter is selected")
var torrentPurgeLog = logger.Scoped("worker/purge-torrents")
var torrentPurgeExecute = torrent_info.PurgeTorrents

var torrentPurgeSettings = kv.NewKVStore[bool](&kv.KVStoreConfig{
	Type: "maintenance:purge-non-video",
})

// torrentPurgeCursor is when the last completed run started, and with which
// filters. A daily run with the same filters checks only what changed since.
type torrentPurgeCursor struct {
	Since   time.Time                 `json:"since"`
	Options torrent_info.PurgeOptions `json:"options"`
}

var torrentPurgeCursorStore = kv.NewKVStore[torrentPurgeCursor](&kv.KVStoreConfig{
	Type: "maintenance:purge-torrents:cursor",
})

// TorrentPurgeStatus is stored in the job log and can be read by any dashboard
// instance, including after a page reload.
type TorrentPurgeStatus struct {
	ID      string `json:"id,omitempty"`
	Status  string `json:"status"`
	Trigger string `json:"trigger,omitempty"`
	torrent_info.PurgeStats
	UpdatedAt time.Time                 `json:"updated_at,omitempty"`
	Error     string                    `json:"error,omitempty"`
	Daily     bool                      `json:"daily"`
	Options   torrent_info.PurgeOptions `json:"options"`
	// Since is set when the run checked only torrents changed after it.
	Since time.Time `json:"since,omitzero"`
}

// torrentPurgeData is the job log payload of a run.
type torrentPurgeData struct {
	Trigger string                    `json:"trigger"`
	Options torrent_info.PurgeOptions `json:"options"`
	Since   time.Time                 `json:"since,omitzero"`
	torrent_info.PurgeStats
}

var torrentPurgeState struct {
	sync.Mutex
	active bool
}

// IsTorrentPurgeDaily reports whether the daily purge is on. It is off by default.
func IsTorrentPurgeDaily() (bool, error) {
	daily := false
	err := torrentPurgeSettings.GetValue("daily", &daily)
	return daily, err
}

func SetTorrentPurgeDaily(daily bool) error {
	return torrentPurgeSettings.Set("daily", daily)
}

// GetTorrentPurgeOptions returns the filters a purge applies. Until one is
// set, only the non-video filter is on.
func GetTorrentPurgeOptions() (torrent_info.PurgeOptions, error) {
	opts := torrent_info.PurgeOptions{NonVideo: true}
	for key, value := range map[string]*bool{"non_video": &opts.NonVideo, "too_small": &opts.TooSmall, "no_match": &opts.NoMatch} {
		if err := torrentPurgeSettings.GetValue(key, value); err != nil {
			return opts, err
		}
	}
	return opts, nil
}

func SetTorrentPurgeOptions(opts torrent_info.PurgeOptions) error {
	for key, value := range map[string]bool{"non_video": opts.NonVideo, "too_small": opts.TooSmall, "no_match": opts.NoMatch} {
		if err := torrentPurgeSettings.Set(key, value); err != nil {
			return err
		}
	}
	return nil
}

// GetTorrentPurgeStatus returns the latest durable result. An active run updates
// its heartbeat every ten seconds, so an interrupted process cannot leave a
// permanently "started" status.
func GetTorrentPurgeStatus() (TorrentPurgeStatus, error) {
	daily, err := IsTorrentPurgeDaily()
	if err != nil {
		return TorrentPurgeStatus{}, err
	}
	opts, err := GetTorrentPurgeOptions()
	if err != nil {
		return TorrentPurgeStatus{}, err
	}
	job, err := job_log.GetLastJobLog[torrentPurgeData](torrentPurgeJobName)
	if err != nil {
		return TorrentPurgeStatus{}, err
	}
	if job == nil {
		return TorrentPurgeStatus{Status: "idle", Daily: daily, Options: opts}, nil
	}
	status := TorrentPurgeStatus{
		ID:        job.Id,
		Status:    job.Status,
		UpdatedAt: job.UpdatedAt,
		Error:     job.Error,
		Daily:     daily,
		Options:   opts,
	}
	if job.Data != nil {
		status.Trigger = job.Data.Trigger
		status.Since = job.Data.Since
		status.PurgeStats = job.Data.PurgeStats
	}
	if status.Status == "started" && time.Since(job.UpdatedAt) > 5*time.Minute {
		status.Status = "interrupted"
		status.Error = "torrent purge heartbeat expired; check the server logs before retrying"
	}
	return status, nil
}

// StartTorrentPurge runs a torrent purge in the background. The advisory lock
// serializes runs across StremThru replicas; the in-process guard also covers
// SQLite.
func StartTorrentPurge(trigger string) (TorrentPurgeStatus, error) {
	torrentPurgeState.Lock()
	defer torrentPurgeState.Unlock()

	if torrentPurgeState.active {
		return TorrentPurgeStatus{}, ErrTorrentPurgeInProgress
	}

	opts, err := GetTorrentPurgeOptions()
	if err != nil {
		return TorrentPurgeStatus{}, err
	}
	if opts == (torrent_info.PurgeOptions{}) {
		return TorrentPurgeStatus{}, ErrTorrentPurgeNothingSelected
	}

	lock := db.NewAdvisoryLock("maintenance", "purge-torrents")
	if lock == nil {
		return TorrentPurgeStatus{}, errors.New("failed to acquire torrent purge lock")
	}
	if !lock.TryAcquire() {
		_ = lock.ReleaseAll()
		if err := lock.Err(); err != nil {
			return TorrentPurgeStatus{}, err
		}
		return TorrentPurgeStatus{}, ErrTorrentPurgeInProgress
	}

	started := time.Now()
	data := torrentPurgeData{Trigger: trigger, Options: opts}
	// A manual run, or one after the filters changed, checks every torrent.
	if trigger == "daily" {
		cursor := torrentPurgeCursor{}
		if err := torrentPurgeCursorStore.GetValue("cursor", &cursor); err != nil {
			_ = lock.ReleaseAll()
			return TorrentPurgeStatus{}, err
		}
		if !cursor.Since.IsZero() && cursor.Options == opts {
			data.Since = cursor.Since.Add(-torrentPurgeCursorOverlap)
		}
	}

	id := started.UTC().Format("2006-01-02T15:04:05.000000000Z") + "-" + uuid.NewString()
	if err := job_log.SaveJobLog(torrentPurgeJobName, id, "started", &data, "", torrentPurgeJobTTL); err != nil {
		_ = lock.ReleaseAll()
		return TorrentPurgeStatus{}, err
	}

	torrentPurgeState.active = true
	go runTorrentPurge(id, data, started, lock)
	return TorrentPurgeStatus{ID: id, Status: "started", Trigger: trigger, UpdatedAt: time.Now().UTC(), Options: opts, Since: data.Since}, nil
}

// runTorrentPurge runs the purge, keeps its status in the job log, and moves the
// cursor of the daily run when it completes.
func runTorrentPurge(id string, data torrentPurgeData, started time.Time, lock db.AdvisoryLock) {
	defer func() {
		if !lock.ReleaseAll() {
			torrentPurgeLog.Error("failed to release torrent purge lock", "job", id, "error", lock.Err())
		}
		torrentPurgeState.Lock()
		torrentPurgeState.active = false
		torrentPurgeState.Unlock()
	}()

	var mu sync.Mutex
	save := func(status, errorMessage string) {
		mu.Lock()
		snapshot := data
		mu.Unlock()
		if err := job_log.SaveJobLog(torrentPurgeJobName, id, status, &snapshot, errorMessage, torrentPurgeJobTTL); err != nil {
			torrentPurgeLog.Error("failed to persist torrent purge status", "job", id, "error", err)
		}
	}

	stop := make(chan struct{})
	var heartbeat sync.WaitGroup
	heartbeat.Go(func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				save("started", "")
			case <-stop:
				return
			}
		}
	})

	stats, cleanErr := torrentPurgeExecute(data.Options, data.Since, func(progress torrent_info.PurgeStats) {
		mu.Lock()
		data.PurgeStats = progress
		mu.Unlock()
	})
	close(stop)
	heartbeat.Wait()

	data.PurgeStats = stats
	if cleanErr != nil {
		save("failed", cleanErr.Error())
		torrentPurgeLog.Error("torrent purge failed", "job", id, "error", cleanErr)
		return
	}
	if err := torrentPurgeCursorStore.Set("cursor", torrentPurgeCursor{Since: started, Options: data.Options}); err != nil {
		torrentPurgeLog.Error("failed to store torrent purge cursor", "job", id, "error", err)
	}
	save("done", "")
	torrentPurgeLog.Info("torrent purge completed", "job", id, "checked", stats.Checked, "no_video", stats.NoVideo, "too_small", stats.TooSmall, "no_match", stats.NoMatch)
}

// runDailyTorrentPurgeIfDue starts a torrent purge when daily cleaning is on and
// the last run started more than a day ago.
func runDailyTorrentPurgeIfDue() {
	daily, err := IsTorrentPurgeDaily()
	if err != nil {
		torrentPurgeLog.Error("failed to read torrent purge schedule", "error", err)
		return
	}
	if !daily {
		return
	}
	job, err := job_log.GetLastJobLog[torrentPurgeData](torrentPurgeJobName)
	if err != nil {
		torrentPurgeLog.Error("failed to read last torrent purge", "error", err)
		return
	}
	if job != nil && time.Since(job.CreatedAt) < torrentPurgeDailyInterval {
		return
	}
	if _, err := StartTorrentPurge("daily"); err != nil && !errors.Is(err, ErrTorrentPurgeInProgress) && !errors.Is(err, ErrTorrentPurgeNothingSelected) {
		torrentPurgeLog.Error("failed to start daily torrent purge", "error", err)
	}
}

// startTorrentPurgeScheduler checks every half hour whether the daily purge is due. It returns a function that stops the checks.
func startTorrentPurgeScheduler() func() {
	stop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(30 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				runDailyTorrentPurgeIfDue()
			case <-stop:
				return
			}
		}
	}()
	return func() { close(stop) }
}
