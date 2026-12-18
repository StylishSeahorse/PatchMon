package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/PatchMon/PatchMon/server-source-code/internal/database"
	"github.com/PatchMon/PatchMon/server-source-code/internal/pgtest"
	"github.com/PatchMon/PatchMon/server-source-code/internal/store"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type fakeDockerAgents struct {
	mu        sync.Mutex
	connected map[string]bool
	sendErr   error
	sent      []dockerActionMessage
}

func (f *fakeDockerAgents) IsConnected(apiID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected[apiID]
}

func (f *fakeDockerAgents) SendJSON(apiID string, v any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return f.sendErr
	}
	msg, ok := v.(dockerActionMessage)
	if !ok {
		return fmt.Errorf("unexpected message %T", v)
	}
	f.sent = append(f.sent, msg)
	return nil
}

type dockerActionsEnv struct {
	t      *testing.T
	d      *database.DB
	agents *fakeDockerAgents
	router http.Handler
	host   string
	ids    map[string]string
}

func newDockerActionsEnv(t *testing.T) *dockerActionsEnv {
	t.Helper()
	ctx := context.Background()
	d := pgtest.Open(t)
	host := "dockeract-" + uuid.NewString()
	repo := "dockeract-" + uuid.NewString()
	if _, err := d.Exec(ctx, `INSERT INTO hosts (id, friendly_name, os_type, os_version, updated_at, api_id, api_key)
		VALUES ($1, $1, 'linux', '1', now(), $1, $1)`, host); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(context.Background(), `DELETE FROM hosts WHERE id = $1`, host)
		_, _ = d.Exec(context.Background(), `DELETE FROM docker_images WHERE repository LIKE $1`, repo+"%")
	})

	ds := store.NewDockerStore(d)
	if _, err := ds.ReceiveDockerData(ctx, host, &store.DockerReceivePayload{
		Containers: []store.DockerReceiveContainer{{
			ContainerID: "abc123def456", Name: "web", ImageName: repo, ImageRepository: repo,
			ImageTag: "1.0", ImageID: "img-web", Status: "exited", State: "exited",
		}},
		Images: []store.DockerReceiveImage{
			{Repository: repo, Tag: "1.0", ImageID: "img-web", Source: "docker-hub"},
		},
		Volumes:   []store.DockerReceiveVolume{{VolumeID: "data", Name: "data", Driver: "local", Scope: "local"}},
		Networks:  []store.DockerReceiveNetwork{{NetworkID: "net123", Name: "backend", Driver: "bridge", Scope: "local"}},
		Collected: []string{"containers", "images", "volumes", "networks"},
	}); err != nil {
		t.Fatal(err)
	}
	one := func(sql string, args ...any) string {
		t.Helper()
		var id string
		if err := d.RawQueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ids := map[string]string{
		"containers": one(`SELECT id FROM docker_containers WHERE host_id = $1`, host),
		"volumes":    one(`SELECT id FROM docker_volumes WHERE host_id = $1`, host),
		"networks":   one(`SELECT id FROM docker_networks WHERE host_id = $1`, host),
		"images":     one(`SELECT id FROM docker_images WHERE repository = $1`, repo),
	}

	agents := &fakeDockerAgents{connected: map[string]bool{}}
	dh := &DockerHandler{docker: ds, agents: agents}
	ih := &IntegrationsHandler{hosts: store.NewHostsStore(d), docker: ds}
	r := chi.NewRouter()
	r.Post("/docker/containers/{id}/remove", dh.RemoveContainer)
	r.Post("/docker/images/{id}/remove", dh.RemoveImage)
	r.Post("/docker/volumes/{id}/remove", dh.RemoveVolume)
	r.Post("/docker/networks/{id}/remove", dh.RemoveNetwork)
	r.Get("/docker/actions/{id}", dh.GetAction)
	r.Post("/agent/docker/actions/{id}/status", ih.ReceiveDockerActionStatus)

	return &dockerActionsEnv{t: t, d: d, agents: agents, router: r, host: host, ids: ids}
}

func (e *dockerActionsEnv) do(method, path, body string, header map[string]string) (int, map[string]any) {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	out := map[string]any{}
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			e.t.Fatalf("%s %s: bad JSON %q", method, path, rec.Body.String())
		}
	}
	return rec.Code, out
}

func (e *dockerActionsEnv) report(actionID, status, errMsg string) (int, map[string]any) {
	e.t.Helper()
	body, _ := json.Marshal(map[string]string{"status": status, "error": errMsg})
	return e.do(http.MethodPost, "/agent/docker/actions/"+actionID+"/status", string(body),
		map[string]string{"X-API-ID": e.host, "X-API-KEY": e.host})
}

func (e *dockerActionsEnv) action(id string) map[string]any {
	e.t.Helper()
	code, out := e.do(http.MethodGet, "/docker/actions/"+id, "", nil)
	if code != http.StatusOK {
		e.t.Fatalf("GET action: %d %v", code, out)
	}
	return out["action"].(map[string]any)
}

func (e *dockerActionsEnv) count(table, id string) int {
	e.t.Helper()
	var n int
	if err := e.d.RawQueryRow(context.Background(), `SELECT COUNT(*) FROM `+table+` WHERE id = $1`, id).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestDockerRemoveRefusedWhenAgentOffline(t *testing.T) {
	e := newDockerActionsEnv(t)
	code, out := e.do(http.MethodPost, "/docker/containers/"+e.ids["containers"]+"/remove", "", nil)
	if code != http.StatusConflict {
		t.Fatalf("status = %d (%v), want 409", code, out)
	}
	if len(e.agents.sent) != 0 {
		t.Fatal("message sent to an offline agent")
	}
	var n int
	if err := e.d.RawQueryRow(context.Background(), `SELECT COUNT(*) FROM docker_actions WHERE host_id = $1`, e.host).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d actions recorded for a refused request", n)
	}
}

func TestDockerRemoveRoundTrip(t *testing.T) {
	cases := []struct {
		path, table, resourceType, ref string
	}{
		{"containers", "docker_containers", store.DockerResourceContainer, "abc123def456"},
		{"volumes", "docker_volumes", store.DockerResourceVolume, "data"},
		{"networks", "docker_networks", store.DockerResourceNetwork, "net123"},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			e := newDockerActionsEnv(t)
			e.agents.connected[e.host] = true
			id := e.ids[tc.path]

			code, out := e.do(http.MethodPost, "/docker/"+tc.path+"/"+id+"/remove", "", nil)
			if code != http.StatusAccepted {
				t.Fatalf("remove: %d %v", code, out)
			}
			actionID := out["action"].(map[string]any)["id"].(string)
			if len(e.agents.sent) != 1 {
				t.Fatalf("sent %d messages, want 1", len(e.agents.sent))
			}
			want := dockerActionMessage{Type: "docker_action", ActionID: actionID, Action: "remove", ResourceType: tc.resourceType, ResourceRef: tc.ref}
			if e.agents.sent[0] != want {
				t.Fatalf("message = %+v, want %+v", e.agents.sent[0], want)
			}
			if got := e.action(actionID)["status"]; got != store.DockerActionPending {
				t.Fatalf("status before report = %v", got)
			}
			if e.count(tc.table, id) != 1 {
				t.Fatal("removed from inventory before the agent reported")
			}

			code, _ = e.do(http.MethodPost, "/agent/docker/actions/"+actionID+"/status", `{"status":"succeeded"}`,
				map[string]string{"X-API-ID": e.host, "X-API-KEY": "wrong"})
			if code != http.StatusUnauthorized {
				t.Fatalf("report with bad key: %d, want 401", code)
			}

			if code, out := e.report(actionID, "succeeded", ""); code != http.StatusOK {
				t.Fatalf("report: %d %v", code, out)
			}
			if got := e.action(actionID)["status"]; got != store.DockerActionSucceeded {
				t.Fatalf("status after report = %v", got)
			}
			if e.count(tc.table, id) != 0 {
				t.Fatal("still in inventory after a successful removal")
			}
			if code, _ := e.report(actionID, "failed", "again"); code != http.StatusConflict {
				t.Fatalf("second report: %d, want 409", code)
			}
		})
	}
}

func TestDockerRemoveFailureIsReported(t *testing.T) {
	e := newDockerActionsEnv(t)
	e.agents.connected[e.host] = true
	id := e.ids["containers"]
	_, out := e.do(http.MethodPost, "/docker/containers/"+id+"/remove", "", nil)
	actionID := out["action"].(map[string]any)["id"].(string)

	if code, _ := e.report(actionID, "done", ""); code != http.StatusBadRequest {
		t.Fatalf("invalid status: %d, want 400", code)
	}
	dockerErr := "Error response from daemon: cannot remove container \"/web\": container is running: stop the container before removing or force remove"
	if code, out := e.report(actionID, "failed", dockerErr+"\x00"); code != http.StatusOK {
		t.Fatalf("report: %d %v", code, out)
	}
	a := e.action(actionID)
	if a["status"] != store.DockerActionFailed || a["error_message"] != dockerErr {
		t.Fatalf("action = %v", a)
	}
	if e.count("docker_containers", id) != 1 {
		t.Fatal("container left the inventory after a failed removal")
	}
}

func TestDockerRemoveImageNeedsHost(t *testing.T) {
	e := newDockerActionsEnv(t)
	e.agents.connected[e.host] = true
	id := e.ids["images"]

	if code, _ := e.do(http.MethodPost, "/docker/images/"+id+"/remove", `{}`, nil); code != http.StatusBadRequest {
		t.Fatalf("no host_id: %d, want 400", code)
	}
	if code, _ := e.do(http.MethodPost, "/docker/images/"+id+"/remove", `{"host_id":"elsewhere"}`, nil); code != http.StatusNotFound {
		t.Fatalf("image not on host: %d, want 404", code)
	}
	code, out := e.do(http.MethodPost, "/docker/images/"+id+"/remove", `{"host_id":"`+e.host+`"}`, nil)
	if code != http.StatusAccepted {
		t.Fatalf("remove image: %d %v", code, out)
	}
	if got := e.agents.sent[0]; got.ResourceType != store.DockerResourceImage || !strings.HasSuffix(got.ResourceRef, ":1.0") {
		t.Fatalf("message = %+v", got)
	}
}

func TestDockerRemoveSendFailureFailsAction(t *testing.T) {
	e := newDockerActionsEnv(t)
	e.agents.connected[e.host] = true
	e.agents.sendErr = errors.New("write: broken pipe")

	code, out := e.do(http.MethodPost, "/docker/networks/"+e.ids["networks"]+"/remove", "", nil)
	if code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", code)
	}
	a := out["action"].(map[string]any)
	if a["status"] != store.DockerActionFailed {
		t.Fatalf("action = %v, want failed", a)
	}
	if e.count("docker_networks", e.ids["networks"]) != 1 {
		t.Fatal("network left the inventory although nothing reached the agent")
	}
}

func TestDockerRemoveUnknownResource(t *testing.T) {
	e := newDockerActionsEnv(t)
	e.agents.connected[e.host] = true
	if code, _ := e.do(http.MethodPost, "/docker/volumes/missing/remove", "", nil); code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", code)
	}
	if code, _ := e.do(http.MethodGet, "/docker/actions/not-a-uuid", "", nil); code != http.StatusBadRequest {
		t.Fatalf("bad action id: %d, want 400", code)
	}
	if code, _ := e.report(uuid.NewString(), "succeeded", ""); code != http.StatusNotFound {
		t.Fatalf("report on unknown action: %d, want 404", code)
	}
}

func TestCleanDockerActionError(t *testing.T) {
	long := strings.Repeat("é", maxDockerActionErrorLen+10)
	if got := cleanDockerActionError(long); len([]rune(got)) != maxDockerActionErrorLen {
		t.Fatalf("len = %d", len([]rune(got)))
	}
	if got := cleanDockerActionError("  bad\x00 byte \xff "); got != "bad byte" {
		t.Fatalf("got %q", got)
	}
}
