package store

import (
	"context"

	"github.com/PatchMon/PatchMon/server-source-code/internal/db"
	"github.com/PatchMon/PatchMon/server-source-code/internal/safeconv"
)

// RunHistoryEntry is a patch run or a Docker action; exactly one is set.
type RunHistoryEntry struct {
	Patch  *db.ListPatchRunsRow
	Docker *db.ListDockerActionsRow
}

// RunHistoryFilter selects and orders the run history.
type RunHistoryFilter struct {
	HostID, Status string
	DockerOnly     bool
	SortBy         string // created_at, started_at, completed_at or status
	Descending     bool
	Limit, Offset  int
}

// History returns one page of patch runs and Docker actions as a single list,
// and how many match in all.
func (s *PatchRunsStore) History(ctx context.Context, f RunHistoryFilter) ([]RunHistoryEntry, int64, error) {
	// Close actions no agent will report on, so they show as failed.
	if err := (&DockerStore{db: s.db}).failStaleActions(ctx); err != nil {
		return nil, 0, err
	}
	q := s.db.DB(ctx).Queries
	total, err := q.CountDockerActions(ctx, db.CountDockerActionsParams{HostID: f.HostID, Status: f.Status})
	if err != nil {
		return nil, 0, err
	}
	if !f.DockerOnly {
		n, err := q.CountPatchRuns(ctx, db.CountPatchRunsParams{HostID: f.HostID, Status: f.Status})
		if err != nil {
			return nil, 0, err
		}
		total += n
	}
	page, err := q.ListRunHistory(ctx, db.ListRunHistoryParams{
		HostID: f.HostID, Status: f.Status, DockerOnly: f.DockerOnly, SortBy: f.SortBy, Descending: f.Descending,
		LimitArg: safeconv.ClampToInt32(f.Limit), OffsetArg: safeconv.ClampToInt32(f.Offset),
	})
	if err != nil {
		return nil, 0, err
	}

	var patchIDs, dockerIDs []string
	for _, r := range page {
		if r.Kind == "docker" {
			dockerIDs = append(dockerIDs, r.ID)
		} else {
			patchIDs = append(patchIDs, r.ID)
		}
	}
	byID := make(map[string]RunHistoryEntry, len(page))
	if len(patchIDs) > 0 {
		rows, err := q.ListPatchRunsByIDs(ctx, patchIDs)
		if err != nil {
			return nil, 0, err
		}
		for _, r := range rows {
			row := db.ListPatchRunsRow(r)
			byID[r.ID] = RunHistoryEntry{Patch: &row}
		}
	}
	if len(dockerIDs) > 0 {
		rows, err := q.ListDockerActions(ctx, db.ListDockerActionsParams{Ids: dockerIDs, RowLimit: safeconv.ClampToInt32(len(dockerIDs))})
		if err != nil {
			return nil, 0, err
		}
		for i := range rows {
			byID[rows[i].ID] = RunHistoryEntry{Docker: &rows[i]}
		}
	}
	out := make([]RunHistoryEntry, 0, len(page))
	for _, r := range page {
		if e, ok := byID[r.ID]; ok {
			out = append(out, e)
		}
	}
	return out, total, nil
}

// CountDockerActionsByStatus returns how many Docker actions have each status.
func (s *PatchRunsStore) CountDockerActionsByStatus(ctx context.Context) (map[string]int, error) {
	rows, err := s.db.DB(ctx).Queries.CountDockerActionsByStatus(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.Status] = int(r.Count)
	}
	return out, nil
}
