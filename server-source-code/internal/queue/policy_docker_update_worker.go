package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/PatchMon/PatchMon/server-source-code/internal/agentregistry"
	hostctx "github.com/PatchMon/PatchMon/server-source-code/internal/context"
	"github.com/PatchMon/PatchMon/server-source-code/internal/dockeractions"
	"github.com/PatchMon/PatchMon/server-source-code/internal/store"
	"github.com/hibiken/asynq"
)

const (
	TypePolicyDockerUpdate = "policy-docker-update"

	// policyDockerUpdateDelay sends a policy's Docker updates after its OS
	// patch runs, so the agent sees the patch run first and holds the
	// container updates until it ends (a package upgrade can restart Docker).
	policyDockerUpdateDelay = 2 * time.Minute
)

// PolicyDockerUpdatePayload asks for the containers with a newer image on one
// host to be updated, on behalf of a policy's scheduled run.
type PolicyDockerUpdatePayload struct {
	Host       string `json:"host,omitempty"` // context host for per-context DB resolution
	HostID     string `json:"host_id"`
	PolicyID   string `json:"policy_id"`
	PolicyName string `json:"policy_name"`
}

// NewPolicyDockerUpdateTask creates the task for one host and one occurrence.
// The task ID makes a repeated dispatch of the same occurrence a no-op.
func NewPolicyDockerUpdateTask(p PolicyDockerUpdatePayload, occurrence time.Time) (*asynq.Task, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return asynq.NewTask(TypePolicyDockerUpdate, b,
		asynq.Queue(QueuePatchPolicySchedule),
		asynq.MaxRetry(0),
		asynq.TaskID(fmt.Sprintf("policy-docker-%s-%s-%d", p.PolicyID, p.HostID, occurrence.Unix()/60)),
		asynq.Retention(AutomationRetention),
	), nil
}

// PolicyDockerUpdateHandler starts the container updates for one host.
type PolicyDockerUpdateHandler struct {
	poolCache *hostctx.PoolCache
	docker    *store.DockerStore
	agents    dockeractions.Agents
	log       *slog.Logger
}

// NewPolicyDockerUpdateHandler creates the handler.
func NewPolicyDockerUpdateHandler(poolCache *hostctx.PoolCache, docker *store.DockerStore, registry *agentregistry.Registry, log *slog.Logger) *PolicyDockerUpdateHandler {
	h := &PolicyDockerUpdateHandler{poolCache: poolCache, docker: docker, log: log}
	if registry != nil {
		h.agents = registry
	}
	return h
}

// ProcessTask implements asynq.Handler.
func (h *PolicyDockerUpdateHandler) ProcessTask(ctx context.Context, t *asynq.Task) error {
	var p PolicyDockerUpdatePayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return err
	}
	hctx, d, err := resolveDBForHost(ctx, p.Host, nil, h.poolCache)
	if err != nil {
		return err
	}
	if d != nil {
		ctx = hostctx.WithDB(hctx, d)
	}
	h.updateHost(ctx, p)
	return nil
}

func (h *PolicyDockerUpdateHandler) updateHost(ctx context.Context, p PolicyDockerUpdatePayload) {
	log := h.log.With("policy_id", p.PolicyID, "host_id", p.HostID)
	apiID, err := h.docker.HostAPIID(ctx, p.HostID)
	if err != nil {
		log.Error("policy_docker_update: load host", "error", err)
		return
	}
	containers, err := h.docker.ContainersToAutoUpdate(ctx, p.HostID)
	if err != nil {
		log.Error("policy_docker_update: list containers", "error", err)
		return
	}
	policyName := p.PolicyName
	started, busy := 0, 0
	for _, c := range containers {
		if !dockeractions.ContainerIDRe.MatchString(c.ContainerID) {
			continue
		}
		req := dockeractions.UpdateContainer(p.HostID, apiID, c.ContainerID, c.Name)
		req.PolicyName = &policyName
		_, err := dockeractions.Start(ctx, h.docker, h.agents, req)
		switch {
		case err == nil:
			started++
		case errors.Is(err, dockeractions.ErrAgentOffline):
			if err := dockeractions.Fail(ctx, h.docker, req, dockerAgentOfflineMessage); err != nil && !errors.Is(err, store.ErrDockerActionInProgress) {
				log.Error("policy_docker_update: record offline agent", "container", c.Name, "error", err)
			}
		case errors.Is(err, store.ErrDockerActionInProgress):
			busy++
		default:
			log.Warn("policy_docker_update: start update", "container", c.Name, "error", err)
		}
	}
	log.Info("policy_docker_update: dispatched", "containers", len(containers), "started", started, "already_running", busy)
}

// enqueuePolicyDockerUpdates schedules the container updates for a policy's
// hosts, policyDockerUpdateDelay after the occurrence's patch runs.
func enqueuePolicyDockerUpdates(qc *asynq.Client, log *slog.Logger, tenantHost, policyID, policyName string, hostIDs []string, occurrence time.Time) {
	for _, hostID := range hostIDs {
		task, err := NewPolicyDockerUpdateTask(PolicyDockerUpdatePayload{Host: tenantHost, HostID: hostID, PolicyID: policyID, PolicyName: policyName}, occurrence)
		if err == nil {
			_, err = qc.Enqueue(task, asynq.ProcessIn(policyDockerUpdateDelay))
		}
		if err != nil && !errors.Is(err, asynq.ErrTaskIDConflict) && !errors.Is(err, asynq.ErrDuplicateTask) {
			log.Error("patch_policy_schedule: enqueue docker updates", "policy_id", policyID, "host_id", hostID, "error", err)
		}
	}
}
