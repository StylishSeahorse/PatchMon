package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"patchmon-agent/pkg/models"
)

func TestSendDockerActionStatus(t *testing.T) {
	var gotPath, gotAPIID string
	var got models.DockerActionStatus
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAPIID = r.Header.Get("X-API-ID")
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","status":"failed"}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	err := c.SendDockerActionStatus(context.Background(), "3f1c9a2e-1111-4222-8333-944455556666",
		&models.DockerActionStatus{Status: "failed", Error: "container is running"})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/v1/docker/actions/3f1c9a2e-1111-4222-8333-944455556666/status" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotAPIID != "test-api-id" {
		t.Fatalf("X-API-ID = %q", gotAPIID)
	}
	if got.Status != "failed" || got.Error != "container is running" {
		t.Fatalf("body = %+v", got)
	}
}

func TestSendDockerActionStatusErrors(t *testing.T) {
	for _, tc := range []struct {
		code      int
		retryable bool
	}{
		{http.StatusConflict, false},
		{http.StatusNotFound, false},
		{http.StatusTooManyRequests, true},
		{http.StatusInternalServerError, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.code)
			_, _ = w.Write([]byte(`{"error":"nope"}`))
		}))
		c := newTestClient(t, srv.URL)
		err := c.SendDockerActionStatus(context.Background(), "3f1c9a2e-1111-4222-8333-944455556666", &models.DockerActionStatus{Status: "succeeded"})
		srv.Close()
		var statusErr *DockerActionStatusError
		if !errors.As(err, &statusErr) || statusErr.StatusCode != tc.code {
			t.Fatalf("%d: err = %v", tc.code, err)
		}
		if statusErr.Retryable() != tc.retryable {
			t.Fatalf("%d: Retryable() = %v, want %v", tc.code, statusErr.Retryable(), tc.retryable)
		}
	}
}
