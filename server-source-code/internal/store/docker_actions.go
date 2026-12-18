package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/PatchMon/PatchMon/server-source-code/internal/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Docker action kinds, resource types and statuses.
const (
	DockerActionRemove = "remove"

	DockerResourceContainer = "container"
	DockerResourceImage     = "image"
	DockerResourceVolume    = "volume"
	DockerResourceNetwork   = "network"

	DockerActionPending   = "pending"
	DockerActionSucceeded = "succeeded"
	DockerActionFailed    = "failed"
)

// DockerActionTimeout is how long an action may stay pending before it is
// reported as failed. The agent gives up on a removal well before this.
const DockerActionTimeout = 3 * time.Minute

// DockerActionTimeoutMessage is the error recorded for an action the agent
// never reported on.
const DockerActionTimeoutMessage = "The agent did not report a result in time. It may have gone offline, or its version may not support removing Docker resources."

// dockerNoneTag is the tag the agent reports for an image known only by digest.
const dockerNoneTag = "<none>"

var (
	// ErrDockerResourceNotFound means the inventory row (or, for an image, its
	// link to the requested host) does not exist.
	ErrDockerResourceNotFound = errors.New("docker resource not found")
	// ErrDockerActionNotPending means the action exists but already has a result.
	ErrDockerActionNotPending = errors.New("docker action is not pending")
)

// DockerAction is an action PatchMon asked an agent to carry out on its Docker host.
type DockerAction struct {
	ID           string     `json:"id"`
	HostID       string     `json:"host_id"`
	Action       string     `json:"action"`
	ResourceType string     `json:"resource_type"`
	InventoryID  string     `json:"inventory_id"`
	ResourceRef  string     `json:"resource_ref"`
	ResourceName string     `json:"resource_name"`
	Status       string     `json:"status"`
	ErrorMessage *string    `json:"error_message"`
	RequestedBy  *string    `json:"requested_by,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	CompletedAt  *time.Time `json:"completed_at"`
}

// DockerRemoveTarget is what the agent needs to remove one Docker resource.
type DockerRemoveTarget struct {
	ResourceType string
	InventoryID  string
	HostID       string
	ApiID        string
	// Ref is what the agent passes to the Docker API: a container or network
	// ID, a volume name, or an image reference.
	Ref  string
	Name string
}

func dockerActionFromDB(a db.DockerAction) *DockerAction {
	return &DockerAction{
		ID:           a.ID,
		HostID:       a.HostID,
		Action:       a.Action,
		ResourceType: a.ResourceType,
		InventoryID:  a.InventoryID,
		ResourceRef:  a.ResourceRef,
		ResourceName: a.ResourceName,
		Status:       a.Status,
		ErrorMessage: a.ErrorMessage,
		RequestedBy:  a.RequestedBy,
		CreatedAt:    pgTime(a.CreatedAt),
		UpdatedAt:    pgTime(a.UpdatedAt),
		CompletedAt:  pgTimePtr(a.CompletedAt),
	}
}

// IsValidDockerResourceType reports whether t names a removable resource type.
func IsValidDockerResourceType(t string) bool {
	switch t {
	case DockerResourceContainer, DockerResourceImage, DockerResourceVolume, DockerResourceNetwork:
		return true
	}
	return false
}

// ImageRemoveRef is the reference the agent removes for an inventory image
// row: repository:tag, or the image ID when the image has no tag.
func ImageRemoveRef(repository, tag, imageID string) string {
	if tag == "" || tag == dockerNoneTag || repository == "" || repository == dockerNoneTag {
		return imageID
	}
	return repository + ":" + tag
}

// GetRemoveTarget looks up the resource to remove. hostID is required for
// images, which are shared between hosts, and ignored otherwise.
func (s *DockerStore) GetRemoveTarget(ctx context.Context, resourceType, inventoryID, hostID string) (*DockerRemoveTarget, error) {
	q := s.db.DB(ctx).Queries
	t := &DockerRemoveTarget{ResourceType: resourceType, InventoryID: inventoryID}
	var err error
	switch resourceType {
	case DockerResourceContainer:
		var row db.GetContainerRemoveTargetRow
		row, err = q.GetContainerRemoveTarget(ctx, inventoryID)
		t.HostID, t.ApiID, t.Ref, t.Name = row.HostID, row.ApiID, row.Ref, row.Name
	case DockerResourceVolume:
		var row db.GetVolumeRemoveTargetRow
		row, err = q.GetVolumeRemoveTarget(ctx, inventoryID)
		t.HostID, t.ApiID, t.Ref, t.Name = row.HostID, row.ApiID, row.Ref, row.Name
	case DockerResourceNetwork:
		var row db.GetNetworkRemoveTargetRow
		row, err = q.GetNetworkRemoveTarget(ctx, inventoryID)
		t.HostID, t.ApiID, t.Ref, t.Name = row.HostID, row.ApiID, row.Ref, row.Name
	case DockerResourceImage:
		if hostID == "" {
			return nil, ErrDockerResourceNotFound
		}
		var row db.GetImageRemoveTargetRow
		row, err = q.GetImageRemoveTarget(ctx, db.GetImageRemoveTargetParams{HostID: hostID, ImageID: inventoryID})
		t.HostID, t.ApiID = row.HostID, row.ApiID
		t.Ref = ImageRemoveRef(row.Repository, row.Tag, row.ImageID)
		t.Name = row.Repository + ":" + row.Tag
	default:
		return nil, fmt.Errorf("unsupported docker resource type %q", resourceType)
	}
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return nil, ErrDockerResourceNotFound
	}
	if err != nil {
		return nil, err
	}
	if t.Ref == "" {
		return nil, ErrDockerResourceNotFound
	}
	return t, nil
}

// CreateRemoveAction records a pending removal of target.
func (s *DockerStore) CreateRemoveAction(ctx context.Context, target *DockerRemoveTarget, requestedBy string) (*DockerAction, error) {
	var by *string
	if requestedBy != "" {
		by = &requestedBy
	}
	row, err := s.db.DB(ctx).Queries.CreateDockerAction(ctx, db.CreateDockerActionParams{
		ID:           uuid.NewString(),
		HostID:       target.HostID,
		Action:       DockerActionRemove,
		ResourceType: target.ResourceType,
		InventoryID:  target.InventoryID,
		ResourceRef:  target.Ref,
		ResourceName: target.Name,
		RequestedBy:  by,
		CreatedAt:    timeToPgTimestamp(ptrTime(time.Now().UTC())),
	})
	if err != nil {
		return nil, err
	}
	return dockerActionFromDB(row), nil
}

// GetAction returns an action, first failing it if it has been pending for
// longer than DockerActionTimeout.
func (s *DockerStore) GetAction(ctx context.Context, id string) (*DockerAction, error) {
	return s.getAction(ctx, id, time.Now().UTC())
}

func (s *DockerStore) getAction(ctx context.Context, id string, now time.Time) (*DockerAction, error) {
	q := s.db.DB(ctx).Queries
	row, err := q.GetDockerAction(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrDockerResourceNotFound
	}
	if err != nil {
		return nil, err
	}
	if row.Status != DockerActionPending || now.Sub(pgTime(row.CreatedAt)) < DockerActionTimeout {
		return dockerActionFromDB(row), nil
	}
	msg := DockerActionTimeoutMessage
	expired, err := q.FinishDockerAction(ctx, db.FinishDockerActionParams{
		ID:           id,
		Status:       DockerActionFailed,
		ErrorMessage: &msg,
		Now:          timeToPgTimestamp(&now),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// The agent reported between the read and the update.
		row, err = q.GetDockerAction(ctx, id)
		if err != nil {
			return nil, err
		}
		return dockerActionFromDB(row), nil
	}
	if err != nil {
		return nil, err
	}
	return dockerActionFromDB(expired), nil
}

// FailAction marks a pending action failed, for example when it could not be
// sent to the agent.
func (s *DockerStore) FailAction(ctx context.Context, id, message string) (*DockerAction, error) {
	now := time.Now().UTC()
	row, err := s.db.DB(ctx).Queries.FinishDockerAction(ctx, db.FinishDockerActionParams{
		ID:           id,
		Status:       DockerActionFailed,
		ErrorMessage: &message,
		Now:          timeToPgTimestamp(&now),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrDockerActionNotPending
	}
	if err != nil {
		return nil, err
	}
	return dockerActionFromDB(row), nil
}

// CompleteAction records the agent's result for a pending action of hostID.
// On success it also removes the resource from the host's inventory, in the
// same transaction.
func (s *DockerStore) CompleteAction(ctx context.Context, id, hostID string, succeeded bool, message string) (*DockerAction, error) {
	d := s.db.DB(ctx)
	tx, err := d.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := d.Queries.WithTx(tx)

	status := DockerActionFailed
	var errMsg *string
	if succeeded {
		status = DockerActionSucceeded
	} else {
		if message == "" {
			message = "Docker did not remove the resource."
		}
		errMsg = &message
	}
	now := time.Now().UTC()
	row, err := q.FinishDockerAction(ctx, db.FinishDockerActionParams{
		ID:           id,
		Status:       status,
		ErrorMessage: errMsg,
		Now:          timeToPgTimestamp(&now),
		HostID:       &hostID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		existing, gerr := q.GetDockerAction(ctx, id)
		if errors.Is(gerr, pgx.ErrNoRows) || (gerr == nil && existing.HostID != hostID) {
			return nil, ErrDockerResourceNotFound
		}
		if gerr != nil {
			return nil, gerr
		}
		return nil, ErrDockerActionNotPending
	}
	if err != nil {
		return nil, err
	}

	if succeeded && row.Action == DockerActionRemove {
		if err := removeFromInventory(ctx, q, row); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return dockerActionFromDB(row), nil
}

func removeFromInventory(ctx context.Context, q *db.Queries, a db.DockerAction) error {
	switch a.ResourceType {
	case DockerResourceContainer:
		return q.DeleteContainerOnHost(ctx, db.DeleteContainerOnHostParams{ID: a.InventoryID, HostID: a.HostID})
	case DockerResourceVolume:
		return q.DeleteVolumeOnHost(ctx, db.DeleteVolumeOnHostParams{ID: a.InventoryID, HostID: a.HostID})
	case DockerResourceNetwork:
		return q.DeleteNetworkOnHost(ctx, db.DeleteNetworkOnHostParams{ID: a.InventoryID, HostID: a.HostID})
	case DockerResourceImage:
		// Images are shared between hosts: drop only this host's link. An image
		// no host links to is hidden from the inventory and later cleaned up.
		if err := q.DeleteDockerImageCheck(ctx, db.DeleteDockerImageCheckParams{HostID: a.HostID, ImageID: a.InventoryID}); err != nil {
			return err
		}
		return q.DeleteDockerHostImage(ctx, db.DeleteDockerHostImageParams{HostID: a.HostID, ImageID: a.InventoryID})
	}
	return nil
}

func ptrTime(t time.Time) *time.Time { return &t }
