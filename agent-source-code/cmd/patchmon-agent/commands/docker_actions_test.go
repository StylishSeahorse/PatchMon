package commands

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"patchmon-agent/internal/config"
	"patchmon-agent/internal/integrations/docker"

	"github.com/sirupsen/logrus"
)

const testActionID = "0f8fad5b-d9cb-469f-a165-70867728950e"

func TestDockerActionRequestValidate(t *testing.T) {
	cases := []struct {
		name string
		req  dockerActionRequest
		ok   bool
	}{
		{"update", dockerActionRequest{ID: testActionID, Action: "update_container", ContainerID: "abcdef012345"}, true},
		{"update full id", dockerActionRequest{ID: testActionID, Action: "update_container", ContainerID: strings.Repeat("a", 64)}, true},
		{"pull", dockerActionRequest{ID: testActionID, Action: "pull_image", Image: "ghcr.io/acme/app:2"}, true},
		{"bad id", dockerActionRequest{ID: "x", Action: "pull_image", Image: "nginx"}, false},
		{"unknown action", dockerActionRequest{ID: testActionID, Action: "rm_rf"}, false},
		{"container name not id", dockerActionRequest{ID: testActionID, Action: "update_container", ContainerID: "web"}, false},
		{"short container id", dockerActionRequest{ID: testActionID, Action: "update_container", ContainerID: "abc"}, false},
		{"empty image", dockerActionRequest{ID: testActionID, Action: "pull_image"}, false},
		{"image with space", dockerActionRequest{ID: testActionID, Action: "pull_image", Image: "nginx --help"}, false},
		{"image with newline", dockerActionRequest{ID: testActionID, Action: "pull_image", Image: "nginx\n"}, false},
		{"image too long", dockerActionRequest{ID: testActionID, Action: "pull_image", Image: strings.Repeat("a", 513)}, false},
	}
	for _, c := range cases {
		if err := c.req.validate(); (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok=%v", c.name, err, c.ok)
		}
	}
}

type fakeUpdater struct {
	update docker.UpdateResult
	pull   docker.PullResult
	err    error
}

func (f fakeUpdater) UpdateContainer(context.Context, string) (docker.UpdateResult, error) {
	return f.update, f.err
}

func (f fakeUpdater) PullImage(context.Context, string) (docker.PullResult, error) {
	return f.pull, f.err
}

func TestPerformDockerActionMessages(t *testing.T) {
	update := dockerActionRequest{Action: "update_container", ContainerID: "abcdef012345"}
	pull := dockerActionRequest{Action: "pull_image", Image: "nginx:1.27"}
	cases := []struct {
		name string
		u    fakeUpdater
		req  dockerActionRequest
		want string
	}{
		{"recreated", fakeUpdater{update: docker.UpdateResult{Name: "web", Image: "nginx:1.27", Recreated: true}}, update, "Updated web to the newest nginx:1.27"},
		{"already newest", fakeUpdater{update: docker.UpdateResult{Name: "web", Image: "nginx:1.27"}}, update, "web already runs the newest nginx:1.27"},
		{"pulled newer", fakeUpdater{pull: docker.PullResult{Reference: "nginx:1.27", Changed: true}}, pull, "Pulled a newer nginx:1.27; recreate containers using it to run it"},
		{"pull unchanged", fakeUpdater{pull: docker.PullResult{Reference: "nginx:1.27"}}, pull, "nginx:1.27 was already the newest image"},
	}
	for _, c := range cases {
		got, err := performDockerAction(context.Background(), c.u, c.req)
		if err != nil || got != c.want {
			t.Errorf("%s: got (%q, %v), want %q", c.name, got, err, c.want)
		}
	}
	boom := errors.New("manifest unknown")
	if _, err := performDockerAction(context.Background(), fakeUpdater{err: boom}, update); !errors.Is(err, boom) {
		t.Errorf("error not passed through: %v", err)
	}
}

func TestDockerActionLogIsCapped(t *testing.T) {
	var l dockerActionLog
	line := strings.Repeat("x", 1000)
	for range 200 {
		l.add(line)
	}
	if n := len(l.String()); n > maxDockerActionOutput {
		t.Errorf("log grew to %d bytes, cap is %d", n, maxDockerActionOutput)
	}
}

// newDockerActionFixture points the agent at a fake server that answers every
// status report with updated=open, and records the statuses it receives.
func newDockerActionFixture(t *testing.T, open bool) *[]string {
	t.Helper()
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path == "/api/v1/docker/actions/"+testActionID+"/status" {
			mu.Lock()
			got = append(got, body["status"]+":"+body["message"])
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]bool{"updated": open})
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yml")
	// The Docker integration is off, so an action that goes ahead fails at once
	// without touching Docker.
	if err := os.WriteFile(cfgPath, []byte("patchmon_server: "+srv.URL+"\napi_version: v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "credentials.yml"), []byte("api_id: patchmon_test\napi_key: k\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := config.New()
	m.SetConfigFile(cfgPath)
	cfg := m.GetConfig()
	cfg.CredentialsFile = filepath.Join(dir, "credentials.yml")
	cfg.LogFile = filepath.Join(dir, "agent.log")
	if err := m.LoadConfig(); err != nil {
		t.Fatal(err)
	}
	if err := m.LoadCredentials(); err != nil {
		t.Fatal(err)
	}
	prevCfg, prevLogger := cfgManager, logger
	cfgManager, logger = m, logrus.New()
	logger.SetOutput(io.Discard)
	t.Cleanup(func() { cfgManager, logger = prevCfg, prevLogger })
	return &got
}

func TestRunDockerActionSkipsActionTheServerClosed(t *testing.T) {
	got := newDockerActionFixture(t, false)
	runDockerAction(context.Background(), dockerActionRequest{ID: testActionID, Action: "update_container", ContainerID: "abcdef012345"})
	if want := []string{"running:"}; !slices.Equal(*got, want) {
		t.Fatalf("statuses = %q, want only the start check %q", *got, want)
	}
}

func TestRunDockerActionReportsOutcome(t *testing.T) {
	got := newDockerActionFixture(t, true)
	runDockerAction(context.Background(), dockerActionRequest{ID: testActionID, Action: "update_container", ContainerID: "abcdef012345"})
	want := []string{"running:", "failed:The Docker integration is turned off on this host"}
	if !slices.Equal(*got, want) {
		t.Fatalf("statuses = %q, want %q", *got, want)
	}
}

func TestWaitForPatchRuns(t *testing.T) {
	prevPoll := patchRunPollInterval
	patchRunPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { patchRunPollInterval = prevPoll })

	if !waitForPatchRuns(context.Background(), time.Second) {
		t.Fatal("waited with no patch run active")
	}

	end, ok := beginPatchRun()
	if !ok {
		t.Fatal("could not start a patch run")
	}
	go func() {
		time.Sleep(30 * time.Millisecond)
		end()
	}()
	start := time.Now()
	if !waitForPatchRuns(context.Background(), time.Second) {
		t.Fatal("gave up although the patch run ended")
	}
	if time.Since(start) < 25*time.Millisecond {
		t.Fatal("did not wait for the patch run")
	}

	end, _ = beginPatchRun()
	defer end()
	if waitForPatchRuns(context.Background(), 20*time.Millisecond) {
		t.Fatal("reported done while a patch run was still active")
	}
}
