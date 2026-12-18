package commands

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"patchmon-agent/internal/client"
	"patchmon-agent/internal/integrations/docker"
	"patchmon-agent/internal/logutil"
	"patchmon-agent/pkg/models"
)

const (
	dockerActionRemove = "remove"

	dockerActionSucceeded = "succeeded"
	dockerActionFailed    = "failed"

	// dockerActionTimeout bounds one Docker call. The server gives up on an
	// action after three minutes, so the result must be in before then.
	dockerActionTimeout = 2 * time.Minute
	// dockerActionReportAttempts is how often a result is sent before giving up.
	dockerActionReportAttempts = 3
	maxDockerActionErrorLen    = 1000
)

var validDockerActionIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// dockerActionRequest is a docker_action message from the server.
type dockerActionRequest struct {
	ActionID     string
	Action       string
	ResourceType string
	ResourceRef  string
}

// Seams for tests.
var (
	dockerIntegrationEnabled = func() bool { return cfgManager.IsIntegrationEnabled("docker") }
	removeDockerResource     = func(ctx context.Context, resourceType, ref string) error {
		d := docker.New(logger)
		defer func() { _ = d.Close() }()
		return d.RemoveResource(ctx, resourceType, ref)
	}
	sendDockerActionStatus = func(ctx context.Context, actionID string, status *models.DockerActionStatus) error {
		return client.New(cfgManager, logger).SendDockerActionStatus(ctx, actionID, status)
	}
	refreshDockerAfterAction = uploadDockerInventory
	dockerActionRetryWait    = 5 * time.Second
)

// validateDockerAction checks a docker_action message. A request whose
// action ID is valid is still worth answering when the rest is not, so the
// server's action does not wait out its timeout.
func validateDockerAction(req dockerActionRequest) (reportable bool, err error) {
	if !validDockerActionIDPattern.MatchString(req.ActionID) {
		return false, errors.New("invalid action_id")
	}
	if req.Action != dockerActionRemove {
		return true, fmt.Errorf("unsupported Docker action %q", req.Action)
	}
	if err := docker.ValidateRemoveTarget(req.ResourceType, req.ResourceRef); err != nil {
		return true, err
	}
	return true, nil
}

// handleDockerAction carries out a docker_action and reports the outcome.
func handleDockerAction(ctx context.Context, req dockerActionRequest) {
	fields := logutil.SanitizeMap(map[string]interface{}{
		"action_id":     req.ActionID,
		"action":        req.Action,
		"resource_type": req.ResourceType,
	})
	reportable, err := validateDockerAction(req)
	if !reportable {
		logger.WithFields(fields).WithError(err).Warn("Ignoring docker_action")
		return
	}

	status := &models.DockerActionStatus{Status: dockerActionSucceeded}
	switch {
	case err != nil:
		logger.WithFields(fields).WithError(err).Warn("Rejecting docker_action")
		status = failedDockerAction("The agent rejected the request: " + err.Error())
	case !dockerIntegrationEnabled():
		status = failedDockerAction("The Docker integration is turned off on this host.")
	default:
		actx, cancel := context.WithTimeout(ctx, dockerActionTimeout)
		err = removeDockerResource(actx, req.ResourceType, req.ResourceRef)
		cancel()
		switch {
		case errors.Is(err, docker.ErrDockerUnavailable):
			status = failedDockerAction("Docker is not running on this host, or the agent cannot reach it.")
		case errors.Is(err, context.DeadlineExceeded):
			status = failedDockerAction("Docker did not finish removing the " + req.ResourceType + " in time.")
		case err != nil:
			status = failedDockerAction(err.Error())
		}
	}
	if status.Status == dockerActionSucceeded {
		logger.WithFields(fields).Info("Docker resource removed")
	} else {
		logger.WithFields(fields).WithField("error", logutil.Sanitize(status.Error)).Warn("Docker resource not removed")
	}

	reportDockerAction(ctx, req.ActionID, status)

	if status.Status == dockerActionSucceeded {
		// Removing an image can leave other rows behind (untagged parents);
		// a fresh inventory keeps the server's view exact.
		refreshDockerAfterAction(ctx)
	}
}

func failedDockerAction(msg string) *models.DockerActionStatus {
	msg = strings.TrimSpace(msg)
	if len(msg) > maxDockerActionErrorLen {
		msg = msg[:maxDockerActionErrorLen]
	}
	return &models.DockerActionStatus{Status: dockerActionFailed, Error: msg}
}

func reportDockerAction(ctx context.Context, actionID string, status *models.DockerActionStatus) {
	for attempt := 1; ; attempt++ {
		sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := sendDockerActionStatus(sctx, actionID, status)
		cancel()
		if err == nil {
			return
		}
		var statusErr *client.DockerActionStatusError
		retryable := !errors.As(err, &statusErr) || statusErr.Retryable()
		if !retryable || attempt >= dockerActionReportAttempts {
			logger.WithField("action_id", logutil.Sanitize(actionID)).WithError(err).Warn("Failed to report docker_action result")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(dockerActionRetryWait):
		}
	}
}
