package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PatchMon/PatchMon/server-source-code/internal/agentregistry"
	hostctx "github.com/PatchMon/PatchMon/server-source-code/internal/context"
	"github.com/PatchMon/PatchMon/server-source-code/internal/database"
	"github.com/PatchMon/PatchMon/server-source-code/internal/db"
	"github.com/PatchMon/PatchMon/server-source-code/internal/pgtest"
	"github.com/PatchMon/PatchMon/server-source-code/internal/store"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

func TestPullableImageRef(t *testing.T) {
	cases := []struct {
		repo, tag string
		want      string
		ok        bool
	}{
		{"nginx", "1.27", "nginx:1.27", true},
		{"ghcr.io/acme/app", "latest", "ghcr.io/acme/app:latest", true},
		{"<none>", "<none>", "", false},
		{"nginx", "<none>", "", false},
		{"", "1", "", false},
	}
	for _, c := range cases {
		got, ok := pullableImageRef(&db.DockerImage{Repository: c.repo, Tag: c.tag})
		if got != c.want || ok != c.ok {
			t.Errorf("%s:%s = (%q, %v), want (%q, %v)", c.repo, c.tag, got, ok, c.want, c.ok)
		}
	}
}

func TestTruncateUTF8(t *testing.T) {
	if got := truncateUTF8("héllo", 2); got != "h" {
		t.Errorf("cut inside é: got %q, want %q", got, "h")
	}
	if got := truncateUTF8("hello", 10); got != "hello" {
		t.Errorf("short string changed: %q", got)
	}
}

// dockerActionHarness wires a DockerHandler to a real database and to a fake
// agent on the other end of a real WebSocket.
type dockerActionHarness struct {
	t        *testing.T
	d        *database.DB
	registry *agentregistry.Registry
	router   chi.Router
}

func newDockerActionHarness(t *testing.T) *dockerActionHarness {
	t.Helper()
	d := pgtest.Open(t)
	provider := &hostctx.DBResolver{Default: d}
	registry := agentregistry.New()
	h := NewDockerHandler(store.NewDockerStore(provider), store.NewHostsStore(provider), registry, store.NewSettingsStore(provider), nil)
	r := chi.NewRouter()
	r.Post("/docker/containers/{id}/update", h.UpdateContainer)
	r.Post("/docker/images/{id}/pull", h.PullImage)
	r.Get("/docker/actions", h.ListActions)
	r.Get("/docker/actions/{id}", h.GetAction)
	r.Post("/docker/actions/{id}/status", h.ReceiveActionStatus)
	return &dockerActionHarness{t: t, d: d, registry: registry, router: r}
}

type testDockerHost struct {
	id, apiID, apiKey string
}

func (h *dockerActionHarness) exec(sql string, args ...any) {
	h.t.Helper()
	if _, err := h.d.Exec(context.Background(), sql, args...); err != nil {
		h.t.Fatalf("%s: %v", sql, err)
	}
}

func (h *dockerActionHarness) addHost(name string) testDockerHost {
	host := testDockerHost{id: uuid.NewString(), apiID: "api-" + uuid.NewString(), apiKey: "key-" + uuid.NewString()}
	h.exec(`INSERT INTO hosts (id, friendly_name, os_type, os_version, api_id, api_key, updated_at) VALUES ($1, $2, 'ubuntu', '24.04', $3, $4, NOW())`,
		host.id, name, host.apiID, host.apiKey)
	return host
}

func (h *dockerActionHarness) addContainer(host testDockerHost, name, dockerID string) string {
	id := uuid.NewString()
	h.exec(`INSERT INTO docker_containers (id, host_id, container_id, name, image_name, image_tag, status, created_at, updated_at) VALUES ($1, $2, $3, $4, 'nginx', '1.27', 'running', NOW(), NOW())`,
		id, host.id, dockerID, name)
	return id
}

func (h *dockerActionHarness) addImage(repo, tag string, onHosts ...testDockerHost) string {
	id := uuid.NewString()
	h.exec(`INSERT INTO docker_images (id, repository, tag, image_id, created_at, updated_at) VALUES ($1, $2, $3, $4, NOW(), NOW())`,
		id, repo, tag, uuid.NewString())
	for _, host := range onHosts {
		h.exec(`INSERT INTO docker_host_images (host_id, image_id, last_seen) VALUES ($1, $2, NOW())`, host.id, id)
	}
	return id
}

// connectAgent registers host's agent and returns the agent end of its WebSocket.
func (h *dockerActionHarness) connectAgent(host testDockerHost) *websocket.Conn {
	h.t.Helper()
	serverSide := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		serverSide <- c
	}))
	h.t.Cleanup(srv.Close)
	agent, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { _ = agent.Close() })
	conn := <-serverSide
	h.t.Cleanup(func() { _ = conn.Close() })
	h.registry.Register(host.apiID, false, "")
	h.registry.SetConnection(host.apiID, conn)
	return agent
}

func (h *dockerActionHarness) do(method, path, body string, agent *testDockerHost) (int, map[string]any) {
	h.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if agent != nil {
		req.Header.Set("X-API-ID", agent.apiID)
		req.Header.Set("X-API-KEY", agent.apiKey)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func readAgentMessage(t *testing.T, agent *websocket.Conn) map[string]string {
	t.Helper()
	_ = agent.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, data, err := agent.ReadMessage()
	if err != nil {
		t.Fatalf("agent read: %v", err)
	}
	var msg map[string]string
	if err := json.Unmarshal(data, &msg); err != nil {
		t.Fatalf("agent message %s: %v", data, err)
	}
	return msg
}

func TestDockerContainerUpdateRoundTrip(t *testing.T) {
	h := newDockerActionHarness(t)
	host := h.addHost("web-01")
	dockerID := strings.Repeat("ab", 32)
	containerID := h.addContainer(host, "web", dockerID)

	// Offline agent: refused, nothing queued.
	code, body := h.do("POST", "/docker/containers/"+containerID+"/update", "", nil)
	if code != http.StatusConflict || !strings.Contains(body["error"].(string), "not connected") {
		t.Fatalf("offline: %d %v", code, body)
	}

	agent := h.connectAgent(host)
	code, body = h.do("POST", "/docker/containers/"+containerID+"/update", "", nil)
	if code != http.StatusAccepted || body["status"] != "queued" || body["target_name"] != "web" {
		t.Fatalf("update: %d %v", code, body)
	}
	actionID := body["id"].(string)

	msg := readAgentMessage(t, agent)
	want := map[string]string{"type": "docker_action", "action_id": actionID, "action": "update_container", "container_id": dockerID}
	for k, v := range want {
		if msg[k] != v {
			t.Errorf("agent message %s = %q, want %q (%v)", k, msg[k], v, msg)
		}
	}

	// A second request while the first is queued is refused.
	if code, body := h.do("POST", "/docker/containers/"+containerID+"/update", "", nil); code != http.StatusConflict {
		t.Fatalf("duplicate: %d %v", code, body)
	}

	// Another host's agent cannot report on this action.
	other := h.addHost("db-01")
	code, body = h.do("POST", "/docker/actions/"+actionID+"/status", `{"status":"completed"}`, &other)
	if code != http.StatusOK || body["updated"] != false {
		t.Fatalf("other host: %d %v", code, body)
	}
	if code, _ := h.do("POST", "/docker/actions/"+actionID+"/status", `{"status":"running"}`, &testDockerHost{apiID: host.apiID, apiKey: "wrong"}); code != http.StatusUnauthorized {
		t.Fatalf("bad key: %d", code)
	}
	if code, _ := h.do("POST", "/docker/actions/"+actionID+"/status", `{"status":"done"}`, &host); code != http.StatusBadRequest {
		t.Fatalf("bad status: %d", code)
	}

	if code, body := h.do("POST", "/docker/actions/"+actionID+"/status", `{"status":"running"}`, &host); code != http.StatusOK || body["updated"] != true {
		t.Fatalf("running: %d %v", code, body)
	}
	code, body = h.do("POST", "/docker/actions/"+actionID+"/status",
		`{"status":"completed","message":"Updated web to the newest nginx:1.27","output":"Pulling nginx:1.27\nUpdated web\n"}`, &host)
	if code != http.StatusOK || body["updated"] != true {
		t.Fatalf("completed: %d %v", code, body)
	}
	// A late report after the action finished changes nothing.
	if _, body := h.do("POST", "/docker/actions/"+actionID+"/status", `{"status":"failed"}`, &host); body["updated"] != false {
		t.Fatalf("late report changed a finished action: %v", body)
	}

	code, body = h.do("GET", "/docker/actions/"+actionID, "", nil)
	if code != http.StatusOK || body["status"] != "completed" || body["message"] != "Updated web to the newest nginx:1.27" ||
		!strings.Contains(body["output"].(string), "Pulling nginx:1.27") || body["started_at"] == nil || body["completed_at"] == nil {
		t.Fatalf("get: %d %v", code, body)
	}

	code, body = h.do("GET", "/docker/actions?host_id="+host.id, "", nil)
	actions, _ := body["actions"].([]any)
	if code != http.StatusOK || len(actions) != 1 || actions[0].(map[string]any)["host_name"] != "web-01" {
		t.Fatalf("list: %d %v", code, body)
	}

	// Finished, so the container can be updated again.
	if code, body := h.do("POST", "/docker/containers/"+containerID+"/update", "", nil); code != http.StatusAccepted {
		t.Fatalf("update again: %d %v", code, body)
	}
}

func TestDockerImagePullRoundTrip(t *testing.T) {
	h := newDockerActionHarness(t)
	host := h.addHost("app-01")
	elsewhere := h.addHost("app-02")
	agent := h.connectAgent(host)
	h.connectAgent(elsewhere)
	imageID := h.addImage("ghcr.io/acme/app", "2", host)
	untagged := h.addImage("<none>", "<none>", host)

	if code, _ := h.do("POST", "/docker/images/"+imageID+"/pull", `{}`, nil); code != http.StatusBadRequest {
		t.Fatalf("no host_id: %d", code)
	}
	if code, body := h.do("POST", "/docker/images/"+imageID+"/pull", `{"host_id":"`+elsewhere.id+`"}`, nil); code != http.StatusBadRequest {
		t.Fatalf("host without the image: %d %v", code, body)
	}
	if code, body := h.do("POST", "/docker/images/"+untagged+"/pull", `{"host_id":"`+host.id+`"}`, nil); code != http.StatusBadRequest {
		t.Fatalf("untagged: %d %v", code, body)
	}

	code, body := h.do("POST", "/docker/images/"+imageID+"/pull", `{"host_id":"`+host.id+`"}`, nil)
	if code != http.StatusAccepted || body["action"] != "pull_image" || body["target"] != "ghcr.io/acme/app:2" {
		t.Fatalf("pull: %d %v", code, body)
	}
	msg := readAgentMessage(t, agent)
	if msg["action"] != "pull_image" || msg["image"] != "ghcr.io/acme/app:2" || msg["action_id"] != body["id"] {
		t.Fatalf("agent message: %v", msg)
	}
}

func TestDockerActionsTimeOutWhenAgentNeverReports(t *testing.T) {
	h := newDockerActionHarness(t)
	host := h.addHost("old-agent")
	queued, running := uuid.NewString(), uuid.NewString()
	h.exec(`INSERT INTO docker_actions (id, host_id, action, target, target_name, status, created_at, updated_at) VALUES ($1, $2, 'update_container', 'aaa', 'a', 'queued', NOW() - interval '2 hours', NOW())`, queued, host.id)
	h.exec(`INSERT INTO docker_actions (id, host_id, action, target, target_name, status, created_at, started_at, updated_at) VALUES ($1, $2, 'update_container', 'bbb', 'b', 'running', NOW() - interval '2 hours', NOW() - interval '2 hours', NOW())`, running, host.id)

	code, body := h.do("GET", "/docker/actions?host_id="+host.id, "", nil)
	if code != http.StatusOK {
		t.Fatalf("list: %d", code)
	}
	for _, a := range body["actions"].([]any) {
		a := a.(map[string]any)
		if a["status"] != "failed" {
			t.Errorf("%s: status %v, want failed", a["target_name"], a["status"])
		}
		msg, _ := a["message"].(string)
		switch a["id"] {
		case queued:
			if !strings.Contains(msg, "did not pick this up") {
				t.Errorf("queued message = %q", msg)
			}
		case running:
			if !strings.Contains(msg, "stopped reporting") {
				t.Errorf("running message = %q", msg)
			}
		}
	}
}
