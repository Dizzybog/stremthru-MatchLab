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

// torrentPurgeRecheckAfter is how long a daily run skips a torrent an
// earlier run kept for a lasting reason. Manual runs check every torrent.
const torrentPurgeRecheckAfter = 30 * 24 * time.Hour

var ErrTorrentPurgeInProgress = errors.New("a torrent purge is already running")
var ErrTorrentPurgeNothingSelected = errors.New("no purge filter is selected")
var torrentPurgeLog = logger.Scoped("worker/purge-torrents")
var torrentPurgeExecute = torrent_info.PurgeTorrents

var torrentPurgeSettings = kv.NewKVStore[bool](&kv.KVStoreConfig{
	Type: "maintenance:purge-non-video",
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
}

type torrentPurgeData struct {
	Trigger string                    `json:"trigger"`
	Options torrent_info.PurgeOptions `json:"options"`
	torrent_info.PurgeStats
}

var torrentPurgeState struct {
	sync.Mutex
	active bool
}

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

	id := time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z") + "-" + uuid.NewString()
	data := torrentPurgeData{Trigger: trigger, Options: opts}
	if err := job_log.SaveJobLog(torrentPurgeJobName, id, "started", &data, "", torrentPurgeJobTTL); err != nil {
		_ = lock.ReleaseAll()
		return TorrentPurgeStatus{}, err
	}

	torrentPurgeState.active = true
	go runTorrentPurge(id, data, lock)
	return TorrentPurgeStatus{ID: id, Status: "started", Trigger: trigger, UpdatedAt: time.Now().UTC(), Options: opts}, nil
}

func runTorrentPurge(id string, data torrentPurgeData, lock db.AdvisoryLock) {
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

	var skipCheckedWithin time.Duration
	if data.Trigger == "daily" {
		skipCheckedWithin = torrentPurgeRecheckAfter
	}
	stats, cleanErr := torrentPurgeExecute(data.Options, skipCheckedWithin, func(progress torrent_info.PurgeStats) {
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
