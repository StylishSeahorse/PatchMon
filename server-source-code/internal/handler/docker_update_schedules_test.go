package handler

import (
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	hostctx "github.com/PatchMon/PatchMon/server-source-code/internal/context"
	"github.com/PatchMon/PatchMon/server-source-code/internal/store"
	"github.com/google/uuid"
)

func TestDockerUpdateSchedules(t *testing.T) {
	h := newDockerActionHarness(t)
	provider := &hostctx.DBResolver{Default: h.d}
	dh := NewDockerHandler(store.NewDockerStore(provider), store.NewHostsStore(provider), h.registry, store.NewSettingsStore(provider), nil)
	h.router.Get("/docker/update-schedules", dh.ListUpdateSchedules)
	h.router.Post("/docker/update-schedules", dh.CreateUpdateSchedule)
	h.router.Delete("/docker/update-schedules/{id}", dh.DeleteUpdateSchedule)

	host, other := h.addHost("web-01"), h.addHost("web-02")
	web := h.addContainer(host, "web", strings.Repeat("a1", 32))
	api := h.addContainer(host, "api", strings.Repeat("a2", 32))
	elsewhere := h.addContainer(other, "db", strings.Repeat("a3", 32))
	create := func(containers, when string) (int, map[string]any) {
		return h.do("POST", "/docker/update-schedules", `{"host_id":"`+host.id+`","container_ids":[`+containers+`],`+when+`}`, nil)
	}
	tomorrow := time.Now().Add(24*time.Hour).Format("2006-01-02") + "T03:00"

	for name, c := range map[string]struct{ containers, when string }{
		"another host's container": {`"` + web + `","` + elsewhere + `"`, `"run_at":"` + tomorrow + `"`},
		"no containers":            {``, `"run_at":"` + tomorrow + `"`},
		"in the past":              {`"` + web + `"`, `"run_at":"2020-01-01T03:00"`},
		"no time":                  {`"` + web + `"`, `"run_at":""`},
		"both kinds":               {`"` + web + `"`, `"run_at":"` + tomorrow + `","recurrence_cron":"0 3 * * *"`},
		"every minute":             {`"` + web + `"`, `"recurrence_cron":"* * * * *"`},
	} {
		if code, body := create(c.containers, c.when); code != http.StatusBadRequest {
			t.Errorf("%s: %d %v, want 400", name, code, body)
		}
	}

	code, once := create(`"`+web+`","`+api+`","`+web+`"`, `"run_at":"`+tomorrow+`"`)
	if code != http.StatusCreated {
		t.Fatalf("once: %d %v", code, once)
	}
	if code, body := create(`"`+web+`"`, `"recurrence_cron":"0 3 * * 0"`); code != http.StatusCreated || body["recurrence_cron"] != "0 3 * * 0" {
		t.Fatalf("weekly: %d %v", code, body)
	}

	_, body := h.do("GET", "/docker/update-schedules?host_id="+host.id, "", nil)
	if n := len(body["schedules"].([]any)); n != 2 {
		t.Fatalf("listed %d schedules, want 2", n)
	}
	id := once["id"].(string)
	for _, want := range []int{http.StatusOK, http.StatusNotFound} {
		if code, _ := h.do("DELETE", "/docker/update-schedules/"+id, "", nil); code != want {
			t.Errorf("delete = %d, want %d", code, want)
		}
	}
}

func TestRunHistoryIncludesDockerActions(t *testing.T) {
	h := newDockerActionHarness(t)
	provider := &hostctx.DBResolver{Default: h.d}
	ph := NewPatchingHandler(store.NewPatchRunsStore(provider), nil, nil, nil, nil, nil, nil, nil, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.router.Get("/patching/runs", ph.ListRuns)
	h.router.Get("/patching/dashboard", ph.Dashboard)
	h.exec(`DELETE FROM docker_actions`) // the database is shared by this package's tests
	h.exec(`DELETE FROM patch_runs`)

	host := h.addHost("web-01")
	patchRun := func(status string, minutesAgo int, dryRun bool) string {
		id := uuid.NewString()
		h.exec(`INSERT INTO patch_runs (id, host_id, job_id, patch_type, status, dry_run, created_at, updated_at) VALUES ($1, $2, $1, 'patch_all', $3, $5, NOW() - make_interval(mins => $4), NOW())`, id, host.id, status, minutesAgo, dryRun)
		return id
	}
	action := func(name, status string, minutesAgo int) string {
		id := uuid.NewString()
		h.exec(`INSERT INTO docker_actions (id, host_id, action, target, target_name, status, message, output, created_at, updated_at) VALUES ($1, $2, 'update_container', $3, $3, $4, 'pull failed', 'log', NOW() - make_interval(mins => $5), NOW())`, id, host.id, name, status, minutesAgo)
		return id
	}
	oldFail, newRun := patchRun("failed", 30, false), patchRun("completed", 5, false)
	patchRun("validated", 1, true)
	dockerFail, dockerDone := action("web", "failed", 20), action("api", "completed", 10)

	ids := func(query string) (out []string, total float64) {
		t.Helper()
		code, body := h.do("GET", "/patching/runs?"+query, "", nil)
		if code != http.StatusOK {
			t.Fatalf("%s: %d %v", query, code, body)
		}
		for _, r := range body["runs"].([]any) {
			out = append(out, r.(map[string]any)["id"].(string))
		}
		return out, body["pagination"].(map[string]any)["total"].(float64)
	}
	for _, c := range []struct {
		query string
		want  []string
		total float64
	}{
		{"include_docker=true&status=failed", []string{dockerFail, oldFail}, 2},
		{"include_docker=true&status=failed&sort_dir=asc", []string{oldFail, dockerFail}, 2},
		{"include_docker=true&status=failed&limit=1&offset=1", []string{oldFail}, 2},
		{"include_docker=true&status=failed&limit=1&offset=9", nil, 2},
		{"include_docker=true&status=completed&host_id=" + host.id, []string{newRun, dockerDone}, 2},
		{"patch_type=docker", []string{dockerDone, dockerFail}, 2},
		{"status=failed", []string{oldFail}, 1},
		{"include_docker=true&patch_type=patch_all&status=failed", []string{oldFail}, 1},
	} {
		got, total := ids(c.query)
		if strings.Join(got, ",") != strings.Join(c.want, ",") || total != c.total {
			t.Errorf("%s: got %v of %v, want %v of %v", c.query, got, total, c.want, c.total)
		}
	}

	_, body := h.do("GET", "/patching/runs?patch_type=docker&status=failed", "", nil)
	run := body["runs"].([]any)[0].(map[string]any)
	if run["patch_type"] != "docker" || run["target_name"] != "web" || run["error_message"] != "pull failed" ||
		run["shell_output"] != "log" || run["hosts"].(map[string]any)["friendly_name"] != "web-01" {
		t.Errorf("docker run = %v", run)
	}

	_, body = h.do("GET", "/patching/dashboard", "", nil)
	if s := body["summary"].(map[string]any); s["failed"] != 2.0 || s["completed"] != 2.0 {
		t.Errorf("summary = %v, want 2 failed and 2 completed", s)
	}
	var recent []string
	for _, r := range body["recent_runs"].([]any) {
		recent = append(recent, r.(map[string]any)["id"].(string))
	}
	if want := []string{newRun, dockerDone, dockerFail, oldFail}; strings.Join(recent, ",") != strings.Join(want, ",") {
		t.Errorf("recent = %v, want %v", recent, want)
	}
}
