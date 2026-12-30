package queue

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	hostctx "github.com/PatchMon/PatchMon/server-source-code/internal/context"
	"github.com/PatchMon/PatchMon/server-source-code/internal/pgtest"
	"github.com/PatchMon/PatchMon/server-source-code/internal/store"
	"github.com/google/uuid"
	"github.com/hibiken/asynq"
)

func TestDockerUpdateSchedulesRunWhenDue(t *testing.T) {
	d := pgtest.Open(t)
	f := dockerScheduleFixture{t: t, d: d}
	ctx := context.Background()
	docker := store.NewDockerStore(&hostctx.DBResolver{Default: d})

	hostA, apiA := f.host("docker-a")
	hostB, _ := f.host("docker-offline")
	web := f.container(hostA, "web", store.ImageStatusUpdateAvailable, false, `{}`)
	f.container(hostA, "untouched", store.ImageStatusUpdateAvailable, false, `{}`)
	late := f.container(hostA, "late", store.ImageStatusUpdateAvailable, false, `{}`)
	f.container(hostB, "app", store.ImageStatusUpdateAvailable, false, `{}`)

	add := func(hostID, names, cron, due string) string {
		id := uuid.NewString()
		f.exec(`INSERT INTO docker_update_schedules (id, host_id, container_names, recurrence_cron, next_run_at) VALUES ($1, $2, string_to_array($3, ','), NULLIF($4, ''), NOW() + $5::interval)`, id, hostID, names, cron, due)
		return id
	}
	once := add(hostA, "web,removed", "", "-1 minute")
	weekly := add(hostB, "app", "0 3 * * 0", "-1 minute")
	missed := add(hostA, "late", "", "-3 hours")
	future := add(hostA, "web", "", "1 hour")

	agents := &fakeAgents{connected: map[string]bool{apiA: true}, sent: map[string][]map[string]string{}}
	h := &DockerScheduleHandler{defaultDB: d, docker: docker, agents: agents, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for range 2 { // the second tick finds nothing due
		if err := h.ProcessTask(ctx, asynq.NewTask(TypeDockerScheduleDispatch, nil)); err != nil {
			t.Fatal(err)
		}
	}

	if sent := agents.sent[apiA]; len(sent) != 1 || sent[0]["container_id"] != web {
		t.Errorf("sent %v, want one update of web (%s), not late (%s)", sent, web, late)
	}

	rows, err := docker.ListActions(ctx, nil, false, 50)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"web": "", "removed": "no container with this name", "late": "was not running", "app": "agent was not connected"}
	if len(rows) != len(want) {
		t.Errorf("recorded %d actions, want %d", len(rows), len(want))
	}
	for _, r := range rows {
		msg := ""
		if r.Message != nil {
			msg = *r.Message
		}
		reason, ok := want[r.TargetName]
		wantStatus := store.DockerActionFailed
		if reason == "" {
			wantStatus = store.DockerActionQueued
		}
		if !ok || !r.Scheduled || r.Status != wantStatus || !strings.Contains(msg, reason) {
			t.Errorf("%s: scheduled %v, %s %q; want %s %q", r.TargetName, r.Scheduled, r.Status, msg, wantStatus, reason)
		}
	}

	left, err := docker.ListUpdateSchedules(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, s := range left {
		ids[s.ID] = true
		if s.ID == weekly && s.LastRunAt.Time.IsZero() {
			t.Error("weekly schedule has no last run")
		}
	}
	if len(left) != 2 || !ids[weekly] || !ids[future] || ids[once] || ids[missed] {
		t.Errorf("schedules left = %v, want the weekly and future ones", ids)
	}
}
