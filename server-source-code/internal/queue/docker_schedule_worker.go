package queue

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/PatchMon/PatchMon/server-source-code/internal/agentregistry"
	"github.com/PatchMon/PatchMon/server-source-code/internal/config"
	hostctx "github.com/PatchMon/PatchMon/server-source-code/internal/context"
	"github.com/PatchMon/PatchMon/server-source-code/internal/database"
	"github.com/PatchMon/PatchMon/server-source-code/internal/db"
	"github.com/PatchMon/PatchMon/server-source-code/internal/dockeractions"
	"github.com/PatchMon/PatchMon/server-source-code/internal/pgtime"
	"github.com/PatchMon/PatchMon/server-source-code/internal/store"
	"github.com/hibiken/asynq"
)

const (
	TypeDockerScheduleDispatch = "docker-schedule-dispatch"

	dockerAgentOfflineMessage = "The agent was not connected when this scheduled update was due"
)

// DockerScheduleHandler updates the containers of Docker update schedules
// that have come due.
type DockerScheduleHandler struct {
	defaultDB *database.DB
	poolCache *hostctx.PoolCache
	docker    *store.DockerStore
	agents    dockeractions.Agents
	log       *slog.Logger
}

// NewDockerScheduleHandler creates the handler.
func NewDockerScheduleHandler(defaultDB *database.DB, poolCache *hostctx.PoolCache, docker *store.DockerStore, registry *agentregistry.Registry, log *slog.Logger) *DockerScheduleHandler {
	h := &DockerScheduleHandler{defaultDB: defaultDB, poolCache: poolCache, docker: docker, log: log}
	if registry != nil {
		h.agents = registry
	}
	return h
}

// ProcessTask implements asynq.Handler.
func (h *DockerScheduleHandler) ProcessTask(ctx context.Context, _ *asynq.Task) error {
	h.processDB(ctx, h.defaultDB)
	if h.poolCache == nil {
		return nil
	}
	for _, host := range h.poolCache.ListHosts() {
		hctx, d, _ := resolveDBForHost(ctx, host, nil, h.poolCache)
		if d == nil {
			continue
		}
		h.processDB(hctx, d)
	}
	return nil
}

func (h *DockerScheduleHandler) processDB(ctx context.Context, d *database.DB) {
	ctx = hostctx.WithDB(ctx, d)
	now := time.Now().UTC()
	due, err := d.Queries.ListDueDockerUpdateSchedules(ctx, pgtime.From(now))
	if err != nil {
		h.log.Error("docker_schedule: list due schedules", "error", err)
		return
	}
	if len(due) == 0 {
		return
	}
	var dbTZ *string
	if s, err := d.Queries.GetFirstSettings(ctx); err == nil {
		dbTZ = s.Timezone
	}
	orgTZ := config.ResolveTimezone(dbTZ, nil)
	for _, sch := range due {
		h.run(ctx, sch, orgTZ, now)
	}
}

func (h *DockerScheduleHandler) run(ctx context.Context, sch db.DockerUpdateSchedule, orgTZ string, now time.Time) {
	log := h.log.With("schedule_id", sch.ID, "host_id", sch.HostID)
	// Claim before starting anything, so a crash never runs an occurrence twice.
	claimed, err := h.docker.ClaimUpdateSchedule(ctx, sch, orgTZ, now)
	if err != nil {
		log.Error("docker_schedule: claim occurrence", "error", err)
		return
	}
	if !claimed {
		return
	}
	apiID, err := h.docker.HostAPIID(ctx, sch.HostID)
	if err != nil {
		log.Error("docker_schedule: load host", "error", err)
		return
	}
	containers, err := h.docker.ContainersByName(ctx, sch.HostID, sch.ContainerNames)
	if err != nil {
		log.Error("docker_schedule: list containers", "error", err)
		return
	}
	idByName := make(map[string]string, len(containers))
	for _, c := range containers {
		idByName[c.Name] = c.ContainerID
	}
	missed := patchPolicyOccurrenceMissed(now, sch.NextRunAt.Time)

	started, failed := 0, 0
	for _, name := range sch.ContainerNames {
		id, exists := idByName[name]
		req := dockeractions.UpdateContainer(sch.HostID, apiID, id, name)
		req.RequestedBy = sch.CreatedByUserID
		req.Scheduled = true
		reason := ""
		switch {
		case missed:
			reason = "PatchMon was not running when this scheduled update was due, so it was skipped"
		case !exists || !dockeractions.ContainerIDRe.MatchString(id):
			reason = "There was no container with this name on the host when this scheduled update was due"
		default:
			_, err := dockeractions.Start(ctx, h.docker, h.agents, req)
			switch {
			case err == nil:
				started++
			case errors.Is(err, store.ErrDockerActionInProgress):
				// Already being updated.
			case errors.Is(err, dockeractions.ErrAgentOffline):
				reason = dockerAgentOfflineMessage
			default: // a failed send has already been recorded
				failed++
				log.Warn("docker_schedule: start update", "container", name, "error", err)
			}
		}
		if reason == "" {
			continue
		}
		failed++
		if req.Target == "" {
			req.Target = name
		}
		if err := dockeractions.Fail(ctx, h.docker, req, reason); err != nil && !errors.Is(err, store.ErrDockerActionInProgress) {
			log.Error("docker_schedule: record failure", "container", name, "error", err)
		}
	}
	log.Info("docker_schedule: dispatched", "containers", len(sch.ContainerNames), "started", started, "failed", failed)
}
