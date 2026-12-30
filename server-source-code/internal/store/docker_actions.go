package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/PatchMon/PatchMon/server-source-code/internal/db"
	"github.com/PatchMon/PatchMon/server-source-code/internal/models"
	"github.com/PatchMon/PatchMon/server-source-code/internal/pgtime"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Docker actions the agent carries out.
const (
	DockerActionUpdateContainer = "update_container"
	DockerActionPullImage       = "pull_image"
)

// Docker action statuses.
const (
	DockerActionQueued    = "queued"
	DockerActionRunning   = "running"
	DockerActionCompleted = "completed"
	DockerActionFailed    = "failed"
)

const (
	// dockerActionQueuedTimeout is how long an agent has to start an action.
	// The agent runs one action at a time, so this covers a queue of updates;
	// an agent that skips a request the server already closed never runs it.
	dockerActionQueuedTimeout = 60 * time.Minute
	// dockerActionRunningTimeout outlasts the agent's own 30-minute limit.
	dockerActionRunningTimeout = 45 * time.Minute

	activeDockerActionIndex = "docker_actions_one_active_per_target"
)

// ErrDockerActionInProgress is returned when the same container or image on
// the host already has a queued or running action.
var ErrDockerActionInProgress = errors.New("an action for this is already queued or running on the host")

// failStaleActions closes actions an agent never picked up or stopped reporting on.
func (s *DockerStore) failStaleActions(ctx context.Context) error {
	now := time.Now()
	return s.db.DB(ctx).Queries.FailStaleDockerActions(ctx, db.FailStaleDockerActionsParams{
		QueuedBefore:  pgtime.From(now.Add(-dockerActionQueuedTimeout)),
		RunningBefore: pgtime.From(now.Add(-dockerActionRunningTimeout)),
	})
}

// CreateAction records a queued action and returns its ID.
// policyName is set for an action a policy's schedule started, scheduled for
// one a Docker update schedule started.
func (s *DockerStore) CreateAction(ctx context.Context, hostID, action, target, targetName string, requestedBy, policyName *string, scheduled bool) (string, error) {
	if err := s.failStaleActions(ctx); err != nil {
		return "", err
	}
	id := uuid.New().String()
	err := s.db.DB(ctx).Queries.CreateDockerAction(ctx, db.CreateDockerActionParams{
		ID:                id,
		HostID:            hostID,
		Action:            action,
		Target:            target,
		TargetName:        targetName,
		RequestedByUserID: requestedBy,
		PolicyName:        policyName,
		Scheduled:         scheduled,
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == activeDockerActionIndex {
		return "", ErrDockerActionInProgress
	}
	return id, err
}

// GetAction returns an action, or nil when there is none with that ID.
func (s *DockerStore) GetAction(ctx context.Context, id string) (*db.ListDockerActionsRow, error) {
	rows, err := s.db.DB(ctx).Queries.ListDockerActions(ctx, db.ListDockerActionsParams{Ids: []string{id}, RowLimit: 1})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// ListActions returns the newest actions, optionally for one host or only
// those still queued or running.
func (s *DockerStore) ListActions(ctx context.Context, hostID *string, activeOnly bool, limit int32) ([]db.ListDockerActionsRow, error) {
	if err := s.failStaleActions(ctx); err != nil {
		return nil, err
	}
	return s.db.DB(ctx).Queries.ListDockerActions(ctx, db.ListDockerActionsParams{
		HostID:     hostID,
		ActiveOnly: &activeOnly,
		RowLimit:   limit,
	})
}

// ReportAction records progress an agent reported for one of its host's
// actions. It reports false when the action is not that host's or has already
// finished, for example because it timed out.
func (s *DockerStore) ReportAction(ctx context.Context, id, hostID, status, message, output string) (bool, error) {
	q := s.db.DB(ctx).Queries
	var n int64
	var err error
	if status == DockerActionRunning {
		n, err = q.MarkDockerActionRunning(ctx, db.MarkDockerActionRunningParams{ID: id, HostID: hostID})
	} else {
		var msg *string
		if message != "" {
			msg = &message
		}
		n, err = q.FinishDockerAction(ctx, db.FinishDockerActionParams{
			ID: id, HostID: hostID, Status: status, Message: msg, Output: output,
		})
	}
	return n > 0, err
}

// ContainerRow returns a container's inventory row, or nil when there is none.
func (s *DockerStore) ContainerRow(ctx context.Context, id string) (*db.DockerContainer, error) {
	c, err := s.db.DB(ctx).Queries.GetContainerByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// ImageRow returns an image's inventory row, or nil when there is none.
func (s *DockerStore) ImageRow(ctx context.Context, id string) (*db.DockerImage, error) {
	img, err := s.db.DB(ctx).Queries.GetImageByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &img, nil
}

// HostHasImage reports whether the host has the image or runs a container on it.
func (s *DockerStore) HostHasImage(ctx context.Context, hostID, imageID string) (bool, error) {
	ids, err := s.db.DB(ctx).Queries.GetHostIDsForImage(ctx, imageID)
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		if id == hostID {
			return true, nil
		}
	}
	return false, nil
}

// AutoUpdateOptOutLabel set to "false" on a container keeps scheduled Docker
// updates away from it. Manual updates still work.
const AutoUpdateOptOutLabel = "patchmon.auto-update"

// autoUpdateOptedOut reports whether a container's labels opt it out.
func autoUpdateOptedOut(labels models.JSON) bool {
	if len(labels) == 0 {
		return false
	}
	var m map[string]string
	if json.Unmarshal(labels, &m) != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(m[AutoUpdateOptOutLabel])) {
	case "false", "0", "no", "off":
		return true
	}
	return false
}

// ContainersToAutoUpdate returns the containers on a host that a scheduled
// Docker update should update: those with an update available or waiting to
// be recreated on a newer image, minus those opted out by label.
func (s *DockerStore) ContainersToAutoUpdate(ctx context.Context, hostID string) ([]models.DockerContainer, error) {
	d := s.db.DB(ctx)
	rows, err := d.Queries.GetContainersByHostID(ctx, hostID)
	if err != nil {
		return nil, err
	}
	containers := convertContainers(rows)
	if err := annotateContainers(ctx, d.Queries, containers); err != nil {
		return nil, err
	}
	var out []models.DockerContainer
	for _, c := range containers {
		if c.UpdateStatus != ImageStatusUpdateAvailable && c.UpdateStatus != ImageStatusRecreateNeeded {
			continue
		}
		if autoUpdateOptedOut(c.Labels) {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// HostAPIID returns the API ID the host's agent connects with.
func (s *DockerStore) HostAPIID(ctx context.Context, hostID string) (string, error) {
	h, err := s.db.DB(ctx).Queries.GetHostByID(ctx, hostID)
	if err != nil {
		return "", err
	}
	return h.ApiID, nil
}
