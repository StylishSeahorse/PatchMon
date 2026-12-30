package handler

import (
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/PatchMon/PatchMon/server-source-code/internal/config"
	"github.com/PatchMon/PatchMon/server-source-code/internal/middleware"
	"github.com/PatchMon/PatchMon/server-source-code/internal/store"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const maxScheduledContainers = 500

func (h *DockerHandler) orgTimezone(r *http.Request) string {
	s, err := h.settings.GetFirst(r.Context())
	if err != nil || s == nil {
		return config.ResolveTimezone(nil, h.cfg)
	}
	return config.ResolveTimezone(s.Timezone, h.cfg)
}

// ListUpdateSchedules handles GET /docker/update-schedules?host_id=.
func (h *DockerHandler) ListUpdateSchedules(w http.ResponseWriter, r *http.Request) {
	var hostID *string
	if v := r.URL.Query().Get("host_id"); v != "" {
		hostID = &v
	}
	rows, err := h.docker.ListUpdateSchedules(r.Context(), hostID)
	if err != nil {
		slog.Error("docker schedules: list failed", "error", err)
		Error(w, http.StatusInternalServerError, "Failed to load scheduled updates")
		return
	}
	out := make([]map[string]interface{}, len(rows))
	for i, s := range rows {
		out[i] = map[string]interface{}{
			"id":              s.ID,
			"host_id":         s.HostID,
			"host_name":       s.HostName,
			"container_names": s.ContainerNames,
			"recurrence_cron": s.RecurrenceCron,
			"next_run_at":     pgTimeToISO(s.NextRunAt),
			"last_run_at":     pgTimeToISOPtr(s.LastRunAt),
			"created_by":      s.CreatedByUsername,
			"created_at":      pgTimeToISO(s.CreatedAt),
		}
	}
	JSON(w, http.StatusOK, map[string]interface{}{"schedules": out, "timezone": h.orgTimezone(r)})
}

// CreateUpdateSchedule handles POST /docker/update-schedules. The body names
// the containers on one host and either run_at, a date and time in the
// organisation timezone, or recurrence_cron.
func (h *DockerHandler) CreateUpdateSchedule(w http.ResponseWriter, r *http.Request) {
	var body struct {
		HostID         string   `json:"host_id"`
		ContainerIDs   []string `json:"container_ids"`
		RunAt          string   `json:"run_at"`
		RecurrenceCron string   `json:"recurrence_cron"`
	}
	if err := decodeJSON(r, &body); err != nil {
		Error(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	switch {
	case body.HostID == "" || len(body.ContainerIDs) == 0:
		Error(w, http.StatusBadRequest, "host_id and container_ids are required")
		return
	case len(body.ContainerIDs) > maxScheduledContainers:
		Error(w, http.StatusBadRequest, "Too many containers in one schedule")
		return
	case (body.RunAt == "") == (body.RecurrenceCron == ""):
		Error(w, http.StatusBadRequest, "Give either run_at or recurrence_cron")
		return
	}

	now, tz := time.Now(), h.orgTimezone(r)
	var next time.Time
	var cron *string
	var err error
	if body.RunAt != "" {
		next, err = store.ParseOneTimeRun(body.RunAt, tz, now)
	} else if err = store.ValidateRecurrenceCron(body.RecurrenceCron); err == nil {
		cron = &body.RecurrenceCron
		next, err = store.NextRecurrence(body.RecurrenceCron, tz, now)
	}
	if err != nil {
		Error(w, http.StatusBadRequest, err.Error())
		return
	}

	containers, err := h.docker.ContainersByID(r.Context(), body.HostID, body.ContainerIDs)
	if err != nil {
		slog.Error("docker schedules: load containers failed", "host_id", body.HostID, "error", err)
		Error(w, http.StatusInternalServerError, "Failed to load containers")
		return
	}
	names := make([]string, len(containers))
	for i, c := range containers {
		names[i] = c.Name
	}
	slices.Sort(names)
	wanted := slices.Clone(body.ContainerIDs)
	slices.Sort(wanted)
	if len(names) != len(slices.Compact(wanted)) {
		Error(w, http.StatusBadRequest, "Some of these containers are no longer on this host. Refresh and select them again")
		return
	}

	var createdBy *string
	if userID, _ := r.Context().Value(middleware.UserIDKey).(string); userID != "" {
		createdBy = &userID
	}
	id, err := h.docker.CreateUpdateSchedule(r.Context(), body.HostID, names, cron, next, createdBy)
	if err != nil {
		slog.Error("docker schedules: create failed", "host_id", body.HostID, "error", err)
		Error(w, http.StatusInternalServerError, "Failed to save the schedule")
		return
	}
	JSON(w, http.StatusCreated, map[string]interface{}{
		"id": id, "container_names": names, "recurrence_cron": cron, "next_run_at": next.Format(time.RFC3339),
	})
}

// DeleteUpdateSchedule handles DELETE /docker/update-schedules/:id.
func (h *DockerHandler) DeleteUpdateSchedule(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := uuid.Parse(id); err != nil {
		Error(w, http.StatusBadRequest, "Invalid schedule ID")
		return
	}
	found, err := h.docker.DeleteUpdateSchedule(r.Context(), id)
	switch {
	case err != nil:
		Error(w, http.StatusInternalServerError, "Failed to cancel the schedule")
	case !found:
		Error(w, http.StatusNotFound, "Scheduled update not found")
	default:
		JSON(w, http.StatusOK, map[string]bool{"deleted": true})
	}
}
