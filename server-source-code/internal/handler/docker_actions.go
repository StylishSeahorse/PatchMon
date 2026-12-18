package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"

	"github.com/PatchMon/PatchMon/server-source-code/internal/db"
	"github.com/PatchMon/PatchMon/server-source-code/internal/middleware"
	"github.com/PatchMon/PatchMon/server-source-code/internal/models"
	"github.com/PatchMon/PatchMon/server-source-code/internal/store"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	maxDockerActionMessage = 1000
	maxDockerActionOutput  = 64 << 10
	defaultDockerActions   = 50
	maxDockerActions       = 200
)

var dockerContainerIDRe = regexp.MustCompile(`^[a-f0-9]{12,64}$`)

// UpdateContainer handles POST /docker/containers/:id/update. It asks the
// container's agent to pull the container's image and recreate the container
// on it when the image changed.
func (h *DockerHandler) UpdateContainer(w http.ResponseWriter, r *http.Request) {
	c, err := h.docker.ContainerRow(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		Error(w, http.StatusInternalServerError, "Failed to load container")
		return
	}
	if c == nil {
		Error(w, http.StatusNotFound, "Container not found")
		return
	}
	if !dockerContainerIDRe.MatchString(c.ContainerID) {
		Error(w, http.StatusBadRequest, "This container's Docker ID is not one PatchMon can send to the agent")
		return
	}
	h.startAction(w, r, c.HostID, store.DockerActionUpdateContainer, c.ContainerID, c.Name, map[string]string{"container_id": c.ContainerID})
}

// PullImage handles POST /docker/images/:id/pull with {"host_id": "..."}. It
// asks that host's agent to pull the image's tag.
func (h *DockerHandler) PullImage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		HostID string `json:"host_id"`
	}
	if err := decodeJSON(r, &body); err != nil || body.HostID == "" {
		Error(w, http.StatusBadRequest, "host_id is required")
		return
	}
	img, err := h.docker.ImageRow(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		Error(w, http.StatusInternalServerError, "Failed to load image")
		return
	}
	if img == nil {
		Error(w, http.StatusNotFound, "Image not found")
		return
	}
	ref, ok := pullableImageRef(img)
	if !ok {
		Error(w, http.StatusBadRequest, "This image has no repository and tag to pull")
		return
	}
	has, err := h.docker.HostHasImage(r.Context(), body.HostID, img.ID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "Failed to load image hosts")
		return
	}
	if !has {
		Error(w, http.StatusBadRequest, "That host does not have this image")
		return
	}
	h.startAction(w, r, body.HostID, store.DockerActionPullImage, ref, ref, map[string]string{"image": ref})
}

// pullableImageRef is the repository:tag to pull for an image row, if it has one.
func pullableImageRef(img *db.DockerImage) (string, bool) {
	if img.Repository == "" || img.Repository == "<none>" || img.Tag == "" || img.Tag == "<none>" {
		return "", false
	}
	return img.Repository + ":" + img.Tag, true
}

// startAction records an action and sends it to the host's agent.
func (h *DockerHandler) startAction(w http.ResponseWriter, r *http.Request, hostID, action, target, targetName string, fields map[string]string) {
	host, err := h.hosts.GetByID(r.Context(), hostID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "Failed to load host")
		return
	}
	if host == nil {
		Error(w, http.StatusNotFound, "Host not found")
		return
	}
	if h.registry == nil || !h.registry.IsConnected(host.ApiID) {
		Error(w, http.StatusConflict, fmt.Sprintf("The agent on %s is not connected", dockerHostName(host)))
		return
	}

	var requestedBy *string
	if userID, _ := r.Context().Value(middleware.UserIDKey).(string); userID != "" {
		requestedBy = &userID
	}
	id, err := h.docker.CreateAction(r.Context(), host.ID, action, target, targetName, requestedBy)
	if errors.Is(err, store.ErrDockerActionInProgress) {
		Error(w, http.StatusConflict, fmt.Sprintf("%s already has an update queued or running on %s", targetName, dockerHostName(host)))
		return
	}
	if err != nil {
		slog.Error("docker action: create failed", "host_id", host.ID, "action", action, "error", err)
		Error(w, http.StatusInternalServerError, "Failed to create the action")
		return
	}

	msg := map[string]string{"type": "docker_action", "action_id": id, "action": action}
	for k, v := range fields {
		msg[k] = v
	}
	payload, _ := json.Marshal(msg)
	if err := h.registry.SendMessage(host.ApiID, websocket.TextMessage, payload); err != nil {
		slog.Warn("docker action: send failed", "host_id", host.ID, "action_id", id, "error", err)
		_, _ = h.docker.ReportAction(r.Context(), id, host.ID, store.DockerActionFailed, "Could not send the request to the agent", "")
		Error(w, http.StatusBadGateway, "Could not send the request to the agent")
		return
	}

	a, err := h.docker.GetAction(r.Context(), id)
	if err != nil || a == nil {
		JSON(w, http.StatusAccepted, map[string]interface{}{"id": id, "status": store.DockerActionQueued})
		return
	}
	JSON(w, http.StatusAccepted, dockerActionJSON(a.ID, a.HostID, dockerHostName(host), a.Action, a.Target, a.TargetName, a.Status, a.Message, a.Output, a.CreatedAt, a.StartedAt, a.CompletedAt, nil))
}

func dockerHostName(h *models.Host) string {
	if h.FriendlyName != "" {
		return h.FriendlyName
	}
	if h.Hostname != nil && *h.Hostname != "" {
		return *h.Hostname
	}
	return h.ID
}

// ListActions handles GET /docker/actions?host_id=&active=true&limit=.
func (h *DockerHandler) ListActions(w http.ResponseWriter, r *http.Request) {
	var hostID *string
	if v := r.URL.Query().Get("host_id"); v != "" {
		hostID = &v
	}
	limit := defaultDockerActions
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 {
		limit = min(v, maxDockerActions)
	}
	rows, err := h.docker.ListActions(r.Context(), hostID, r.URL.Query().Get("active") == "true", int32(limit)) //nolint:gosec // bounded above
	if err != nil {
		Error(w, http.StatusInternalServerError, "Failed to load Docker actions")
		return
	}
	out := make([]map[string]interface{}, len(rows))
	for i, a := range rows {
		out[i] = dockerActionJSON(a.ID, a.HostID, a.HostName, a.Action, a.Target, a.TargetName, a.Status, a.Message, a.Output, a.CreatedAt, a.StartedAt, a.CompletedAt, a.RequestedByUsername)
	}
	JSON(w, http.StatusOK, map[string]interface{}{"actions": out})
}

// GetAction handles GET /docker/actions/:id.
func (h *DockerHandler) GetAction(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := uuid.Parse(id); err != nil {
		Error(w, http.StatusBadRequest, "Invalid action ID")
		return
	}
	a, err := h.docker.GetAction(r.Context(), id)
	if err != nil {
		Error(w, http.StatusInternalServerError, "Failed to load Docker action")
		return
	}
	if a == nil {
		Error(w, http.StatusNotFound, "Docker action not found")
		return
	}
	JSON(w, http.StatusOK, dockerActionJSON(a.ID, a.HostID, "", a.Action, a.Target, a.TargetName, a.Status, a.Message, a.Output, a.CreatedAt, a.StartedAt, a.CompletedAt, nil))
}

// ReceiveActionStatus handles POST /docker/actions/:id/status from an agent.
func (h *DockerHandler) ReceiveActionStatus(w http.ResponseWriter, r *http.Request) {
	host, ok := authenticateAgentRequest(w, r, h.hosts)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	if _, err := uuid.Parse(id); err != nil {
		Error(w, http.StatusBadRequest, "Invalid action ID")
		return
	}
	var body struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		Output  string `json:"output"`
	}
	if err := decodeJSON(r, &body); err != nil {
		Error(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	switch body.Status {
	case store.DockerActionRunning, store.DockerActionCompleted, store.DockerActionFailed:
	default:
		Error(w, http.StatusBadRequest, "status must be running, completed or failed")
		return
	}
	updated, err := h.docker.ReportAction(r.Context(), id, host.ID, body.Status,
		truncateUTF8(body.Message, maxDockerActionMessage), truncateUTF8(body.Output, maxDockerActionOutput))
	if err != nil {
		slog.Error("docker action: status update failed", "action_id", id, "error", err)
		Error(w, http.StatusInternalServerError, "Failed to save the action status")
		return
	}
	// An action that is not this host's, or that already finished (for
	// example timed out), is acknowledged so the agent stops retrying.
	JSON(w, http.StatusOK, map[string]bool{"updated": updated})
}

// truncateUTF8 cuts s to at most n bytes without splitting a character.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

func dockerActionJSON(id, hostID, hostName, action, target, targetName, status string, message *string, output string, created, started, completed pgtype.Timestamp, requestedBy *string) map[string]interface{} {
	return map[string]interface{}{
		"id":           id,
		"host_id":      hostID,
		"host_name":    hostName,
		"action":       action,
		"target":       target,
		"target_name":  targetName,
		"status":       status,
		"message":      message,
		"output":       output,
		"created_at":   pgTimeToISO(created),
		"started_at":   pgTimeToISOPtr(started),
		"completed_at": pgTimeToISOPtr(completed),
		"requested_by": requestedBy,
	}
}
