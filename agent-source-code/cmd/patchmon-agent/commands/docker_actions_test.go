package commands

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"patchmon-agent/internal/client"
	"patchmon-agent/internal/integrations/docker"
	"patchmon-agent/pkg/models"
)

const testActionID = "3f1c9a2e-1111-4222-8333-944455556666"

type dockerActionHarness struct {
	mu        sync.Mutex
	enabled   bool
	removeErr error
	sendErrs  []error
	removed   []string
	reports   []models.DockerActionStatus
	refreshed int
}

func newDockerActionHarness(t *testing.T) *dockerActionHarness {
	t.Helper()
	h := &dockerActionHarness{enabled: true}
	prevEnabled, prevRemove, prevSend, prevRefresh, prevWait :=
		dockerIntegrationEnabled, removeDockerResource, sendDockerActionStatus, refreshDockerAfterAction, dockerActionRetryWait
	t.Cleanup(func() {
		dockerIntegrationEnabled, removeDockerResource, sendDockerActionStatus, refreshDockerAfterAction, dockerActionRetryWait =
			prevEnabled, prevRemove, prevSend, prevRefresh, prevWait
	})
	dockerIntegrationEnabled = func() bool { return h.enabled }
	removeDockerResource = func(_ context.Context, typ, ref string) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.removed = append(h.removed, typ+":"+ref)
		return h.removeErr
	}
	sendDockerActionStatus = func(_ context.Context, id string, st *models.DockerActionStatus) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		if id != testActionID {
			return fmt.Errorf("unexpected action id %q", id)
		}
		h.reports = append(h.reports, *st)
		if len(h.sendErrs) > 0 {
			err := h.sendErrs[0]
			h.sendErrs = h.sendErrs[1:]
			return err
		}
		return nil
	}
	refreshDockerAfterAction = func(context.Context) { h.refreshed++ }
	dockerActionRetryWait = time.Millisecond
	return h
}

func removeReq(typ, ref string) dockerActionRequest {
	return dockerActionRequest{ActionID: testActionID, Action: "remove", ResourceType: typ, ResourceRef: ref}
}

func TestHandleDockerActionSuccess(t *testing.T) {
	h := newDockerActionHarness(t)
	handleDockerAction(context.Background(), removeReq(docker.ResourceVolume, "pg_data"))

	if len(h.removed) != 1 || h.removed[0] != "volume:pg_data" {
		t.Fatalf("removed = %v", h.removed)
	}
	if len(h.reports) != 1 || h.reports[0] != (models.DockerActionStatus{Status: "succeeded"}) {
		t.Fatalf("reports = %+v", h.reports)
	}
	if h.refreshed != 1 {
		t.Fatalf("inventory refreshed %d times, want 1", h.refreshed)
	}
}

func TestHandleDockerActionReportsDockerError(t *testing.T) {
	h := newDockerActionHarness(t)
	h.removeErr = errors.New("Error response from daemon: cannot remove container: container is running")
	handleDockerAction(context.Background(), removeReq(docker.ResourceContainer, "abc123def456"))

	if len(h.reports) != 1 || h.reports[0].Status != "failed" || !strings.Contains(h.reports[0].Error, "container is running") {
		t.Fatalf("reports = %+v", h.reports)
	}
	if h.refreshed != 0 {
		t.Fatal("inventory refreshed after a failed removal")
	}
}

func TestHandleDockerActionFailsWithoutDocker(t *testing.T) {
	h := newDockerActionHarness(t)
	h.removeErr = docker.ErrDockerUnavailable
	handleDockerAction(context.Background(), removeReq(docker.ResourceNetwork, "abc123def456"))
	if len(h.reports) != 1 || h.reports[0].Status != "failed" || !strings.Contains(h.reports[0].Error, "Docker is not running") {
		t.Fatalf("reports = %+v", h.reports)
	}

	h = newDockerActionHarness(t)
	h.enabled = false
	handleDockerAction(context.Background(), removeReq(docker.ResourceNetwork, "abc123def456"))
	if len(h.removed) != 0 {
		t.Fatal("removed a resource with the Docker integration turned off")
	}
	if len(h.reports) != 1 || !strings.Contains(h.reports[0].Error, "turned off") {
		t.Fatalf("reports = %+v", h.reports)
	}
}

func TestHandleDockerActionRejectsInvalidRequests(t *testing.T) {
	h := newDockerActionHarness(t)
	for _, req := range []dockerActionRequest{
		{ActionID: testActionID, Action: "prune", ResourceType: docker.ResourceImage, ResourceRef: "nginx:1"},
		removeReq("service", "abc123def456"),
		removeReq(docker.ResourceContainer, "web; rm -rf /"),
	} {
		handleDockerAction(context.Background(), req)
	}
	if len(h.removed) != 0 {
		t.Fatalf("invalid requests reached Docker: %v", h.removed)
	}
	if len(h.reports) != 3 {
		t.Fatalf("reports = %+v, want 3 failures", h.reports)
	}
	for _, r := range h.reports {
		if r.Status != "failed" || !strings.HasPrefix(r.Error, "The agent rejected the request") {
			t.Fatalf("report = %+v", r)
		}
	}

	// Without a usable action ID there is nothing to report against.
	h = newDockerActionHarness(t)
	handleDockerAction(context.Background(), dockerActionRequest{ActionID: "../x", Action: "remove", ResourceType: docker.ResourceVolume, ResourceRef: "data"})
	if len(h.removed) != 0 || len(h.reports) != 0 {
		t.Fatalf("bad action id: removed %v, reports %v", h.removed, h.reports)
	}
}

func TestReportDockerActionRetries(t *testing.T) {
	h := newDockerActionHarness(t)
	h.sendErrs = []error{errors.New("connection reset"), &client.DockerActionStatusError{StatusCode: 503}}
	handleDockerAction(context.Background(), removeReq(docker.ResourceVolume, "data"))
	if len(h.reports) != 3 {
		t.Fatalf("sent %d reports, want 3 (two retries)", len(h.reports))
	}

	h = newDockerActionHarness(t)
	h.sendErrs = []error{&client.DockerActionStatusError{StatusCode: 409}}
	handleDockerAction(context.Background(), removeReq(docker.ResourceVolume, "data"))
	if len(h.reports) != 1 {
		t.Fatalf("retried a report the server refused: %d sends", len(h.reports))
	}
}

func TestFailedDockerActionTruncates(t *testing.T) {
	st := failedDockerAction("  " + strings.Repeat("x", maxDockerActionErrorLen+50) + "  ")
	if len(st.Error) != maxDockerActionErrorLen || st.Status != "failed" {
		t.Fatalf("len = %d, status = %q", len(st.Error), st.Status)
	}
}
