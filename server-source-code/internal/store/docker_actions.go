package store

import (
	"context"
	"errors"
	"time"

	"github.com/PatchMon/PatchMon/server-source-code/internal/db"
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
func (s *DockerStore) CreateAction(ctx context.Context, hostID, action, target, targetName string, requestedBy *string) (string, error) {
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
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == activeDockerActionIndex {
		return "", ErrDockerActionInProgress
	}
	return id, err
}

// GetAction returns an action, or nil when there is none with that ID.
func (s *DockerStore) GetAction(ctx context.Context, id string) (*db.DockerAction, error) {
	a, err := s.db.DB(ctx).Queries.GetDockerActionByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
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
