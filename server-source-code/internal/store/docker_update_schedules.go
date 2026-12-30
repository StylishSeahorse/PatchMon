package store

import (
	"context"
	"errors"
	"time"

	"github.com/PatchMon/PatchMon/server-source-code/internal/db"
	"github.com/PatchMon/PatchMon/server-source-code/internal/models"
	"github.com/PatchMon/PatchMon/server-source-code/internal/pgtime"
	"github.com/google/uuid"
)

// oneTimeLayout is a one-time schedule's date and time as the form sends it:
// wall-clock time in the organisation timezone.
const oneTimeLayout = "2006-01-02T15:04"

// ParseOneTimeRun reads a one-time schedule's wall-clock time in the IANA zone
// tz. It must lie after now. The result is UTC.
func ParseOneTimeRun(v, tz string, now time.Time) (time.Time, error) {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	at, err := time.ParseInLocation(oneTimeLayout, v, loc)
	if err != nil {
		return time.Time{}, errors.New("run_at must be a date and time like 2027-01-31T03:00")
	}
	if !at.After(now) {
		return time.Time{}, errors.New("run_at must be in the future")
	}
	return at.UTC(), nil
}

// ContainersByID returns the given inventory rows that belong to hostID.
func (s *DockerStore) ContainersByID(ctx context.Context, hostID string, ids []string) ([]models.DockerContainer, error) {
	return s.hostContainers(ctx, hostID, ids, func(c models.DockerContainer) string { return c.ID })
}

// ContainersByName returns the host's containers with the given names.
func (s *DockerStore) ContainersByName(ctx context.Context, hostID string, names []string) ([]models.DockerContainer, error) {
	return s.hostContainers(ctx, hostID, names, func(c models.DockerContainer) string { return c.Name })
}

func (s *DockerStore) hostContainers(ctx context.Context, hostID string, keys []string, key func(models.DockerContainer) string) ([]models.DockerContainer, error) {
	rows, err := s.db.DB(ctx).Queries.GetContainersByHostID(ctx, hostID)
	if err != nil {
		return nil, err
	}
	want := make(map[string]bool, len(keys))
	for _, k := range keys {
		want[k] = true
	}
	var out []models.DockerContainer
	for _, c := range convertContainers(rows) {
		if want[key(c)] {
			out = append(out, c)
		}
	}
	return out, nil
}

// CreateUpdateSchedule schedules updates of the named containers on a host.
// cron is nil for a schedule that runs once.
func (s *DockerStore) CreateUpdateSchedule(ctx context.Context, hostID string, names []string, cron *string, next time.Time, createdBy *string) (string, error) {
	id := uuid.New().String()
	return id, s.db.DB(ctx).Queries.CreateDockerUpdateSchedule(ctx, db.CreateDockerUpdateScheduleParams{
		ID: id, HostID: hostID, ContainerNames: names, RecurrenceCron: cron,
		NextRunAt: pgtime.From(next), CreatedByUserID: createdBy,
	})
}

// ListUpdateSchedules returns the schedules, soonest first, optionally for one host.
func (s *DockerStore) ListUpdateSchedules(ctx context.Context, hostID *string) ([]db.ListDockerUpdateSchedulesRow, error) {
	return s.db.DB(ctx).Queries.ListDockerUpdateSchedules(ctx, hostID)
}

// DeleteUpdateSchedule removes a schedule, reporting whether it existed.
func (s *DockerStore) DeleteUpdateSchedule(ctx context.Context, id string) (bool, error) {
	n, err := s.db.DB(ctx).Queries.DeleteDockerUpdateSchedule(ctx, id)
	return n > 0, err
}

// ClaimUpdateSchedule moves a due schedule past its current occurrence, or
// removes it when it runs once. It reports false when another worker did so.
func (s *DockerStore) ClaimUpdateSchedule(ctx context.Context, sch db.DockerUpdateSchedule, tz string, now time.Time) (bool, error) {
	q := s.db.DB(ctx).Queries
	if sch.RecurrenceCron == nil {
		n, err := q.FinishOneTimeDockerUpdateSchedule(ctx, db.FinishOneTimeDockerUpdateScheduleParams{ID: sch.ID, NextRunAt: sch.NextRunAt})
		return n > 0, err
	}
	next, err := NextRecurrence(*sch.RecurrenceCron, tz, now)
	if err != nil {
		return false, err
	}
	n, err := q.AdvanceDockerUpdateSchedule(ctx, db.AdvanceDockerUpdateScheduleParams{
		ID: sch.ID, NextRunAt: pgtime.From(next), LastRunAt: pgtime.From(now), ExpectedNextRunAt: sch.NextRunAt,
	})
	return n > 0, err
}
