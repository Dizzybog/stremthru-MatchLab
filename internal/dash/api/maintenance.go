package dash_api

import (
	"errors"
	"net/http"
	"time"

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

// The non-video purge runs in the background: removing torrents across a large
// library can exceed proxy timeouts. GET returns durable status across
// dashboard reloads or instances; PATCH turns the daily run on or off.
func handleNonVideoPurge(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		status, err := worker.GetNonVideoPurgeStatus()
		if err != nil {
			SendError(w, r, err)
			return
		}
		SendData(w, r, http.StatusOK, status)
	case http.MethodPost:
		status, err := worker.StartNonVideoPurge("manual")
		if err != nil {
			if errors.Is(err, worker.ErrNonVideoPurgeInProgress) {
				ErrorLocked(r).WithMessage(err.Error()).WithCause(err).Send(w, r)
			} else {
				SendError(w, r, err)
			}
			return
		}
		SendData(w, r, http.StatusAccepted, status)
	case http.MethodPatch:
		var request struct {
			Daily bool `json:"daily"`
		}
		if err := ReadRequestBodyJSON(r, &request); err != nil {
			SendError(w, r, err)
			return
		}
		if err := worker.SetNonVideoPurgeDaily(request.Daily); err != nil {
			SendError(w, r, err)
			return
		}
		status, err := worker.GetNonVideoPurgeStatus()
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
	router.HandleFunc("/maintenance/purge-non-video", authed(handleNonVideoPurge))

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
