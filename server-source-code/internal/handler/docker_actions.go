package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/PatchMon/PatchMon/server-source-code/internal/middleware"
	"github.com/PatchMon/PatchMon/server-source-code/internal/store"
	"github.com/PatchMon/PatchMon/server-source-code/internal/util"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// maxDockerActionErrorLen caps the Docker error text an agent may report.
const maxDockerActionErrorLen = 2000

// dockerAgentSender is the part of the agent registry the Docker actions use.
type dockerAgentSender interface {
	IsConnected(apiID string) bool
	SendJSON(apiID string, v any) error
}

// dockerActionMessage is the docker_action WebSocket message sent to the agent.
type dockerActionMessage struct {
	Type         string `json:"type"`
	ActionID     string `json:"action_id"`
	Action       string `json:"action"`
	ResourceType string `json:"resource_type"`
	ResourceRef  string `json:"resource_ref"`
}

var dockerResourceLabels = map[string]string{
	store.DockerResourceContainer: "container",
	store.DockerResourceImage:     "image",
	store.DockerResourceVolume:    "volume",
	store.DockerResourceNetwork:   "network",
}

// RemoveContainer handles POST /docker/containers/{id}/remove.
func (h *DockerHandler) RemoveContainer(w http.ResponseWriter, r *http.Request) {
	h.removeResource(w, r, store.DockerResourceContainer)
}

// RemoveImage handles POST /docker/images/{id}/remove. The body names the
// host to remove the image from: {"host_id": "..."}.
func (h *DockerHandler) RemoveImage(w http.ResponseWriter, r *http.Request) {
	h.removeResource(w, r, store.DockerResourceImage)
}

// RemoveVolume handles POST /docker/volumes/{id}/remove.
func (h *DockerHandler) RemoveVolume(w http.ResponseWriter, r *http.Request) {
	h.removeResource(w, r, store.DockerResourceVolume)
}

// RemoveNetwork handles POST /docker/networks/{id}/remove.
func (h *DockerHandler) RemoveNetwork(w http.ResponseWriter, r *http.Request) {
	h.removeResource(w, r, store.DockerResourceNetwork)
}

// removeResource asks the host's agent to remove a Docker resource. It
// answers 202 with a pending action; the client polls GET /docker/actions/{id}
// for the agent's result.
func (h *DockerHandler) removeResource(w http.ResponseWriter, r *http.Request, resourceType string) {
	label := dockerResourceLabels[resourceType]
	id := chi.URLParam(r, "id")
	if id == "" {
		Error(w, http.StatusBadRequest, "Resource ID is required")
		return
	}
	var hostID string
	if resourceType == store.DockerResourceImage {
		var body struct {
			HostID string `json:"host_id"`
		}
		if err := decodeJSON(r, &body); err != nil {
			Error(w, http.StatusBadRequest, "Invalid JSON body")
			return
		}
		hostID = strings.TrimSpace(body.HostID)
		if hostID == "" {
			Error(w, http.StatusBadRequest, "host_id is required to remove an image")
			return
		}
	}

	target, err := h.docker.GetRemoveTarget(r.Context(), resourceType, id, hostID)
	if errors.Is(err, store.ErrDockerResourceNotFound) {
		if resourceType == store.DockerResourceImage {
			Error(w, http.StatusNotFound, "Image not found on that host")
			return
		}
		Error(w, http.StatusNotFound, "Docker "+label+" not found")
		return
	}
	if err != nil {
		slog.Error("docker remove: lookup failed", "resource_type", resourceType, "id", id, "error", err)
		Error(w, http.StatusInternalServerError, "Failed to look up Docker "+label)
		return
	}

	if h.agents == nil || !h.agents.IsConnected(target.ApiID) {
		Error(w, http.StatusConflict, "The host's agent is not connected, so the "+label+" cannot be removed. Try again when the agent is online.")
		return
	}

	userID, _ := r.Context().Value(middleware.UserIDKey).(string)
	action, err := h.docker.CreateRemoveAction(r.Context(), target, userID)
	if err != nil {
		slog.Error("docker remove: create action failed", "resource_type", resourceType, "id", id, "error", err)
		Error(w, http.StatusInternalServerError, "Failed to create the remove request")
		return
	}

	msg := dockerActionMessage{
		Type:         "docker_action",
		ActionID:     action.ID,
		Action:       store.DockerActionRemove,
		ResourceType: resourceType,
		ResourceRef:  target.Ref,
	}
	if err := h.agents.SendJSON(target.ApiID, msg); err != nil {
		slog.Warn("docker remove: send to agent failed", "action_id", action.ID, "host_id", target.HostID, "error", err)
		if failed, ferr := h.docker.FailAction(r.Context(), action.ID, "The request could not be sent to the agent."); ferr == nil {
			action = failed
		}
		JSON(w, http.StatusBadGateway, map[string]interface{}{
			"error":  "The request could not be sent to the agent",
			"action": action,
		})
		return
	}

	slog.Info("docker remove: sent to agent", "action_id", action.ID, "host_id", target.HostID,
		"resource_type", resourceType, "inventory_id", id, "user_id", userID)
	JSON(w, http.StatusAccepted, map[string]interface{}{"action": action})
}

// GetAction handles GET /docker/actions/{id}.
func (h *DockerHandler) GetAction(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := uuid.Parse(id); err != nil {
		Error(w, http.StatusBadRequest, "Invalid action ID")
		return
	}
	action, err := h.docker.GetAction(r.Context(), id)
	if errors.Is(err, store.ErrDockerResourceNotFound) {
		Error(w, http.StatusNotFound, "Action not found")
		return
	}
	if err != nil {
		Error(w, http.StatusInternalServerError, "Failed to fetch action")
		return
	}
	JSON(w, http.StatusOK, map[string]interface{}{"action": action})
}

type dockerActionStatusReq struct {
	Status string `json:"status"`
	Error  string `json:"error"`
}

// cleanDockerActionError makes an agent-reported error safe to store and show.
func cleanDockerActionError(s string) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "")
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxDockerActionErrorLen {
		s = string([]rune(s)[:maxDockerActionErrorLen])
	}
	return s
}

// ReceiveDockerActionStatus handles POST /api/v1/docker/actions/{id}/status
// (agent endpoint, API key auth). The agent reports whether it carried out
// the action; on success the resource leaves the host's inventory.
func (h *IntegrationsHandler) ReceiveDockerActionStatus(w http.ResponseWriter, r *http.Request) {
	apiID := r.Header.Get("X-API-ID")
	apiKey := r.Header.Get("X-API-KEY")
	if apiID == "" || apiKey == "" {
		JSON(w, http.StatusUnauthorized, map[string]string{"error": "API credentials required"})
		return
	}
	host, err := h.hosts.GetByApiID(r.Context(), apiID)
	if err != nil || host == nil {
		JSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid API credentials"})
		return
	}
	if ok, err := util.VerifyAPIKey(apiKey, host.ApiKey); err != nil || !ok {
		JSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid API credentials"})
		return
	}

	actionID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(actionID); err != nil {
		JSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid action ID"})
		return
	}
	var body dockerActionStatusReq
	if err := decodeJSON(r, &body); err != nil {
		JSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON body"})
		return
	}
	var succeeded bool
	switch body.Status {
	case store.DockerActionSucceeded:
		succeeded = true
	case store.DockerActionFailed:
	default:
		JSON(w, http.StatusBadRequest, map[string]string{"error": "status must be succeeded or failed"})
		return
	}

	action, err := h.docker.CompleteAction(r.Context(), actionID, host.ID, succeeded, cleanDockerActionError(body.Error))
	switch {
	case errors.Is(err, store.ErrDockerResourceNotFound):
		JSON(w, http.StatusNotFound, map[string]string{"error": "Action not found"})
		return
	case errors.Is(err, store.ErrDockerActionNotPending):
		JSON(w, http.StatusConflict, map[string]string{"error": "Action already has a result"})
		return
	case err != nil:
		slog.Error("docker action: failed to store result", "action_id", actionID, "host_id", host.ID, "error", err)
		JSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to store action result"})
		return
	}
	slog.Info("docker action: result received", "action_id", action.ID, "host_id", host.ID,
		"resource_type", action.ResourceType, "status", action.Status)
	JSON(w, http.StatusOK, map[string]string{"id": action.ID, "status": action.Status})
}
