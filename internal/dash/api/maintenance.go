package dash_api

import (
	"errors"
	"net/http"
	"time"

	"github.com/MunifTanjim/stremthru/internal/torrent_info"
	"github.com/MunifTanjim/stremthru/internal/worker"

	"github.com/MunifTanjim/stremthru/internal/server"
)

type GetMaintenanceStatusData struct {
	IsActive bool   `json:"is_active"`
	EndsAt   string `json:"ends_at"`
}

func handleGetMaintenanceStatus(w http.ResponseWriter, r *http.Request) {
	data := GetMaintenanceStatusData{
		IsActive: server.IsMaintenanceActive(),
	}
	if data.IsActive {
		if endsAt := server.GetMaintenanceEndTime(); !endsAt.IsZero() {
			data.EndsAt = endsAt.Format(time.RFC3339)
		}
	}
	SendData(w, r, 200, data)
}

type StartMaintenanceRequest struct {
	Duration string `json:"duration"`
}

func handleActivateMaintenance(w http.ResponseWriter, r *http.Request) {
	request := &StartMaintenanceRequest{}
	if err := ReadRequestBodyJSON(r, request); err != nil {
		SendError(w, r, err)
		return
	}

	duration := 1 * time.Minute
	if request.Duration != "" {
		d, err := time.ParseDuration(request.Duration)
		if err != nil {
			ErrorBadRequest(r).Append(Error{
				Location:     "duration",
				LocationType: server.LocationTypeBody,
				Message:      "invalid duration format",
			}).Send(w, r)
			return
		}
		duration = d
	}

	server.ActivateMaintenance(duration)

	data := GetMaintenanceStatusData{
		IsActive: server.IsMaintenanceActive(),
	}
	if data.IsActive {
		if endsAt := server.GetMaintenanceEndTime(); !endsAt.IsZero() {
			data.EndsAt = endsAt.Format(time.RFC3339)
		}
	}
	SendData(w, r, 200, data)
}

func handleDeactivateMaintenance(w http.ResponseWriter, r *http.Request) {
	server.DeactivateMaintenance()
	SendData(w, r, 200, GetMaintenanceStatusData{
		IsActive: false,
	})
}

// The torrent purge runs in the background: removing torrents across a large
// library can exceed proxy timeouts. GET returns durable status across
// dashboard reloads or instances; PATCH sets the filters and the daily run.
func handleTorrentPurge(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		status, err := worker.GetTorrentPurgeStatus()
		if err != nil {
			SendError(w, r, err)
			return
		}
		SendData(w, r, http.StatusOK, status)
	case http.MethodPost:
		status, err := worker.StartTorrentPurge("manual")
		if err != nil {
			if errors.Is(err, worker.ErrTorrentPurgeInProgress) {
				ErrorLocked(r).WithMessage(err.Error()).WithCause(err).Send(w, r)
			} else if errors.Is(err, worker.ErrTorrentPurgeNothingSelected) {
				ErrorBadRequest(r).WithMessage(err.Error()).Send(w, r)
			} else {
				SendError(w, r, err)
			}
			return
		}
		SendData(w, r, http.StatusAccepted, status)
	case http.MethodPatch:
		var request struct {
			Daily   *bool                      `json:"daily"`
			Options *torrent_info.PurgeOptions `json:"options"`
		}
		if err := ReadRequestBodyJSON(r, &request); err != nil {
			SendError(w, r, err)
			return
		}
		if request.Daily != nil {
			if err := worker.SetTorrentPurgeDaily(*request.Daily); err != nil {
				SendError(w, r, err)
				return
			}
		}
		if request.Options != nil {
			if err := worker.SetTorrentPurgeOptions(*request.Options); err != nil {
				SendError(w, r, err)
				return
			}
		}
		status, err := worker.GetTorrentPurgeStatus()
		if err != nil {
			SendError(w, r, err)
			return
		}
		SendData(w, r, http.StatusOK, status)
	default:
		ErrorMethodNotAllowed(r).Send(w, r)
	}
}

func AddMaintenanceEndpoints(router *http.ServeMux) {
	authed := EnsureAuthed
	router.HandleFunc("/maintenance/purge-torrents", authed(handleTorrentPurge))

	router.HandleFunc("/maintenance", authed(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			handleGetMaintenanceStatus(w, r)
		case http.MethodPost:
			handleActivateMaintenance(w, r)
		case http.MethodDelete:
			handleDeactivateMaintenance(w, r)
		default:
			ErrorMethodNotAllowed(r).Send(w, r)
		}
	}))
}
