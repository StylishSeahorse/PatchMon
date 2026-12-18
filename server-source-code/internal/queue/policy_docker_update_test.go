package queue

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"

	hostctx "github.com/PatchMon/PatchMon/server-source-code/internal/context"
	"github.com/PatchMon/PatchMon/server-source-code/internal/database"
	"github.com/PatchMon/PatchMon/server-source-code/internal/pgtest"
	"github.com/PatchMon/PatchMon/server-source-code/internal/store"
	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/hibiken/asynq"
)

// fakeAgents records the Docker messages sent to connected agents.
type fakeAgents struct {
	mu        sync.Mutex
	connected map[string]bool
	sent      map[string][]map[string]string
}

func (f *fakeAgents) IsConnected(apiID string) bool { return f.connected[apiID] }

func (f *fakeAgents) SendMessage(apiID string, _ int, data []byte) error {
	var m map[string]string
	_ = json.Unmarshal(data, &m)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent[apiID] = append(f.sent[apiID], m)
	return nil
}

type dockerScheduleFixture struct {
	t *testing.T
	d *database.DB
}

func (f dockerScheduleFixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.d.Exec(context.Background(), sql, args...); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
}

func (f dockerScheduleFixture) host(name string) (id, apiID string) {
	id, apiID = uuid.NewString(), "api-"+uuid.NewString()
	f.exec(`INSERT INTO hosts (id, friendly_name, os_type, os_version, api_id, api_key, status, updated_at) VALUES ($1, $2, 'ubuntu', '24.04', $3, $3, 'active', NOW())`, id, name, apiID)
	return id, apiID
}

// container adds a container whose image has the given check status on the
// host; stale marks it as running an older image than the one pulled.
func (f dockerScheduleFixture) container(hostID, name, checkStatus string, stale bool, labels string) string {
	imageID, dockerID := uuid.NewString(), uuid.NewString()
	dockerID = dockerID[:8] + dockerID[9:13] // 12 hex characters
	f.exec(`INSERT INTO docker_images (id, repository, tag, image_id, created_at, updated_at) VALUES ($1, $2, '1', $3, NOW(), NOW())`, imageID, "img-"+name, uuid.NewString())
	f.exec(`INSERT INTO docker_image_checks (id, host_id, image_id, status, checked_at, updated_at) VALUES ($1, $2, $3, $4, NOW(), NOW())`, uuid.NewString(), hostID, imageID, checkStatus)
	f.exec(`INSERT INTO docker_containers (id, host_id, container_id, name, image_id, image_name, image_tag, status, labels, image_stale, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, '1', 'running', $7::jsonb, $8, NOW(), NOW())`,
		uuid.NewString(), hostID, dockerID, name, imageID, "img-"+name, labels, stale)
	return dockerID
}

func TestScheduledPolicyUpdatesDockerContainers(t *testing.T) {
	d := pgtest.Open(t)
	f := dockerScheduleFixture{t: t, d: d}
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	hostA, apiA := f.host("docker-a")
	hostB, apiB := f.host("docker-offline")
	wantUpdate := f.container(hostA, "web", store.ImageStatusUpdateAvailable, false, `{}`)
	wantRecreate := f.container(hostA, "api", store.ImageStatusUpToDate, true, `{}`)
	f.container(hostA, "cache", store.ImageStatusUpToDate, false, `{}`)
	f.container(hostA, "db", store.ImageStatusUpdateAvailable, false, `{"`+store.AutoUpdateOptOutLabel+`": "false"}`)
	f.container(hostB, "web", store.ImageStatusUpdateAvailable, false, `{}`)

	policyID := uuid.NewString()
	f.exec(`INSERT INTO patch_policies (id, name, patch_delay_type, recurrence_cron, recurrence_next_run_at, docker_auto_update, updated_at) VALUES ($1, 'Nightly', 'immediate', '0 1 * * *', NOW() - interval '1 minute', true, NOW())`, policyID)
	for _, h := range []string{hostA, hostB} {
		f.exec(`INSERT INTO patch_policy_assignments (id, patch_policy_id, target_type, target_id, updated_at) VALUES ($1, $2, 'host', $3, NOW())`, uuid.NewString(), policyID, h)
	}

	mr := miniredis.RunT(t)
	opt := asynq.RedisClientOpt{Addr: mr.Addr()}
	qc := asynq.NewClient(opt)
	t.Cleanup(func() { _ = qc.Close() })
	inspector := asynq.NewInspector(opt)
	t.Cleanup(func() { _ = inspector.Close() })

	res := &hostctx.DBResolver{Default: d}
	sched := NewPatchPolicyScheduleHandler(d, nil, store.NewPatchRunsStore(res), store.NewPatchPoliciesStore(res), qc, log)
	if err := sched.ProcessTask(ctx, asynq.NewTask(TypePatchPolicyScheduleDispatch, nil)); err != nil {
		t.Fatal(err)
	}

	// Neither host has outdated packages, so no patch runs, but both get a
	// delayed Docker update task.
	var runs int
	if err := d.RawQueryRow(ctx, `SELECT COUNT(*) FROM patch_runs WHERE policy_id = $1`, policyID).Scan(&runs); err != nil {
		t.Fatal(err)
	}
	if runs != 0 {
		t.Errorf("patch runs = %d, want 0", runs)
	}
	scheduled, err := inspector.ListScheduledTasks(QueuePatchPolicySchedule)
	if err != nil {
		t.Fatal(err)
	}
	var payloads []PolicyDockerUpdatePayload
	for _, ti := range scheduled {
		if ti.Type != TypePolicyDockerUpdate {
			continue
		}
		var p PolicyDockerUpdatePayload
		_ = json.Unmarshal(ti.Payload, &p)
		payloads = append(payloads, p)
	}
	if len(payloads) != 2 {
		t.Fatalf("scheduled docker update tasks = %d (%+v), want one per host", len(payloads), payloads)
	}

	agents := &fakeAgents{connected: map[string]bool{apiA: true}, sent: map[string][]map[string]string{}}
	worker := &PolicyDockerUpdateHandler{docker: store.NewDockerStore(res), agents: agents, log: log}
	for _, p := range payloads {
		b, _ := json.Marshal(p)
		if err := worker.ProcessTask(ctx, asynq.NewTask(TypePolicyDockerUpdate, b)); err != nil {
			t.Fatal(err)
		}
	}

	var sentTo []string
	for _, m := range agents.sent[apiA] {
		if m["type"] != "docker_action" || m["action"] != "update_container" {
			t.Errorf("unexpected message %v", m)
		}
		sentTo = append(sentTo, m["container_id"])
	}
	slices.Sort(sentTo)
	want := []string{wantUpdate, wantRecreate}
	slices.Sort(want)
	if !slices.Equal(sentTo, want) {
		t.Errorf("updated containers %q, want only web (update available) and api (recreate needed) %q", sentTo, want)
	}
	if len(agents.sent[apiB]) != 0 {
		t.Errorf("sent to an offline agent: %v", agents.sent[apiB])
	}

	rows, err := store.NewDockerStore(res).ListActions(ctx, &hostA, false, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("actions = %d, want 2", len(rows))
	}
	for _, r := range rows {
		if r.PolicyName == nil || *r.PolicyName != "Nightly" || r.RequestedByUsername != nil {
			t.Errorf("action %s: policy %v, user %v; want policy Nightly and no user", r.TargetName, r.PolicyName, r.RequestedByUsername)
		}
	}

	// A second delivery of the same occurrence starts nothing new.
	b, _ := json.Marshal(PolicyDockerUpdatePayload{HostID: hostA, PolicyID: policyID, PolicyName: "Nightly"})
	if err := worker.ProcessTask(ctx, asynq.NewTask(TypePolicyDockerUpdate, b)); err != nil {
		t.Fatal(err)
	}
	if n := len(agents.sent[apiA]); n != 2 {
		t.Errorf("messages after a repeat = %d, want still 2", n)
	}
}
