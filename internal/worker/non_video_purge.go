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

const nonVideoPurgeJobName = "purge-non-video"
const nonVideoPurgeJobTTL = 7 * 24 * time.Hour
const nonVideoPurgeDailyInterval = 24 * time.Hour

var ErrNonVideoPurgeInProgress = errors.New("a non-video purge is already running")
var nonVideoPurgeLog = logger.Scoped("worker/purge-non-video")
var nonVideoPurgeExecute = torrent_info.PurgeNonVideoTorrents

var nonVideoPurgeSettings = kv.NewKVStore[bool](&kv.KVStoreConfig{
	Type: "maintenance:purge-non-video",
})

// NonVideoPurgeStatus is stored in the job log and can be read by any dashboard
// instance, including after a page reload.
type NonVideoPurgeStatus struct {
	ID        string    `json:"id,omitempty"`
	Status    string    `json:"status"`
	Trigger   string    `json:"trigger,omitempty"`
	Checked   int64     `json:"checked"`
	NoVideo   int64     `json:"no_video"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
	Error     string    `json:"error,omitempty"`
	Daily     bool      `json:"daily"`
}

type nonVideoPurgeData struct {
	Trigger string `json:"trigger"`
	torrent_info.NonVideoPurgeStats
}

var nonVideoPurgeState struct {
	sync.Mutex
	active bool
}

func IsNonVideoPurgeDaily() (bool, error) {
	daily := false
	err := nonVideoPurgeSettings.GetValue("daily", &daily)
	return daily, err
}

func SetNonVideoPurgeDaily(daily bool) error {
	return nonVideoPurgeSettings.Set("daily", daily)
}

// GetNonVideoPurgeStatus returns the latest durable result. An active run updates
// its heartbeat every ten seconds, so an interrupted process cannot leave a
// permanently "started" status.
func GetNonVideoPurgeStatus() (NonVideoPurgeStatus, error) {
	daily, err := IsNonVideoPurgeDaily()
	if err != nil {
		return NonVideoPurgeStatus{}, err
	}
	job, err := job_log.GetLastJobLog[nonVideoPurgeData](nonVideoPurgeJobName)
	if err != nil {
		return NonVideoPurgeStatus{}, err
	}
	if job == nil {
		return NonVideoPurgeStatus{Status: "idle", Daily: daily}, nil
	}
	status := NonVideoPurgeStatus{
		ID:        job.Id,
		Status:    job.Status,
		UpdatedAt: job.UpdatedAt,
		Error:     job.Error,
		Daily:     daily,
	}
	if job.Data != nil {
		status.Trigger = job.Data.Trigger
		status.Checked = job.Data.Checked
		status.NoVideo = job.Data.NoVideo
	}
	if status.Status == "started" && time.Since(job.UpdatedAt) > 5*time.Minute {
		status.Status = "interrupted"
		status.Error = "non-video purge heartbeat expired; check the server logs before retrying"
	}
	return status, nil
}

// StartNonVideoPurge runs a non-video purge in the background. The advisory lock
// serializes runs across StremThru replicas; the in-process guard also covers
// SQLite.
func StartNonVideoPurge(trigger string) (NonVideoPurgeStatus, error) {
	nonVideoPurgeState.Lock()
	defer nonVideoPurgeState.Unlock()

	if nonVideoPurgeState.active {
		return NonVideoPurgeStatus{}, ErrNonVideoPurgeInProgress
	}

	lock := db.NewAdvisoryLock("maintenance", "purge-non-video")
	if lock == nil {
		return NonVideoPurgeStatus{}, errors.New("failed to acquire non-video purge lock")
	}
	if !lock.TryAcquire() {
		_ = lock.ReleaseAll()
		if err := lock.Err(); err != nil {
			return NonVideoPurgeStatus{}, err
		}
		return NonVideoPurgeStatus{}, ErrNonVideoPurgeInProgress
	}

	id := time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z") + "-" + uuid.NewString()
	data := nonVideoPurgeData{Trigger: trigger}
	if err := job_log.SaveJobLog(nonVideoPurgeJobName, id, "started", &data, "", nonVideoPurgeJobTTL); err != nil {
		_ = lock.ReleaseAll()
		return NonVideoPurgeStatus{}, err
	}

	nonVideoPurgeState.active = true
	go runNonVideoPurge(id, data, lock)
	return NonVideoPurgeStatus{ID: id, Status: "started", Trigger: trigger, UpdatedAt: time.Now().UTC()}, nil
}

func runNonVideoPurge(id string, data nonVideoPurgeData, lock db.AdvisoryLock) {
	defer func() {
		if !lock.ReleaseAll() {
			nonVideoPurgeLog.Error("failed to release non-video purge lock", "job", id, "error", lock.Err())
		}
		nonVideoPurgeState.Lock()
		nonVideoPurgeState.active = false
		nonVideoPurgeState.Unlock()
	}()

	var mu sync.Mutex
	save := func(status, errorMessage string) {
		mu.Lock()
		snapshot := data
		mu.Unlock()
		if err := job_log.SaveJobLog(nonVideoPurgeJobName, id, status, &snapshot, errorMessage, nonVideoPurgeJobTTL); err != nil {
			nonVideoPurgeLog.Error("failed to persist non-video purge status", "job", id, "error", err)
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

	stats, cleanErr := nonVideoPurgeExecute(func(progress torrent_info.NonVideoPurgeStats) {
		mu.Lock()
		data.NonVideoPurgeStats = progress
		mu.Unlock()
	})
	close(stop)
	heartbeat.Wait()

	data.NonVideoPurgeStats = stats
	if cleanErr != nil {
		save("failed", cleanErr.Error())
		nonVideoPurgeLog.Error("non-video purge failed", "job", id, "error", cleanErr)
		return
	}
	save("done", "")
	nonVideoPurgeLog.Info("non-video purge completed", "job", id, "checked", stats.Checked, "no_video", stats.NoVideo)
}

// runDailyNonVideoPurgeIfDue starts a non-video purge when daily cleaning is on and
// the last run started more than a day ago.
func runDailyNonVideoPurgeIfDue() {
	daily, err := IsNonVideoPurgeDaily()
	if err != nil {
		nonVideoPurgeLog.Error("failed to read non-video purge schedule", "error", err)
		return
	}
	if !daily {
		return
	}
	job, err := job_log.GetLastJobLog[nonVideoPurgeData](nonVideoPurgeJobName)
	if err != nil {
		nonVideoPurgeLog.Error("failed to read last non-video purge", "error", err)
		return
	}
	if job != nil && time.Since(job.CreatedAt) < nonVideoPurgeDailyInterval {
		return
	}
	if _, err := StartNonVideoPurge("daily"); err != nil && !errors.Is(err, ErrNonVideoPurgeInProgress) {
		nonVideoPurgeLog.Error("failed to start daily non-video purge", "error", err)
	}
}

// startNonVideoPurgeScheduler checks every half hour whether the daily deep
// clean is due. It returns a function that stops the checks.
func startNonVideoPurgeScheduler() func() {
	stop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(30 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				runDailyNonVideoPurgeIfDue()
			case <-stop:
				return
			}
		}
	}()
	return func() { close(stop) }
}
