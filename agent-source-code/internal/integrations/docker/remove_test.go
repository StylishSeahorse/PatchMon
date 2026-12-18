package docker

import (
	"context"
	"errors"
	"fmt"
	"testing"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

type fakeRemover struct {
	calls []string
	err   error
	image client.ImageRemoveOptions
	ctr   client.ContainerRemoveOptions
	vol   client.VolumeRemoveOptions
}

func (f *fakeRemover) ContainerRemove(_ context.Context, id string, o client.ContainerRemoveOptions) (client.ContainerRemoveResult, error) {
	f.calls = append(f.calls, "container:"+id)
	f.ctr = o
	return client.ContainerRemoveResult{}, f.err
}

func (f *fakeRemover) ImageRemove(_ context.Context, id string, o client.ImageRemoveOptions) (client.ImageRemoveResult, error) {
	f.calls = append(f.calls, "image:"+id)
	f.image = o
	return client.ImageRemoveResult{}, f.err
}

func (f *fakeRemover) VolumeRemove(_ context.Context, id string, o client.VolumeRemoveOptions) (client.VolumeRemoveResult, error) {
	f.calls = append(f.calls, "volume:"+id)
	f.vol = o
	return client.VolumeRemoveResult{}, f.err
}

func (f *fakeRemover) NetworkRemove(_ context.Context, id string, _ client.NetworkRemoveOptions) (client.NetworkRemoveResult, error) {
	f.calls = append(f.calls, "network:"+id)
	return client.NetworkRemoveResult{}, f.err
}

const fullID = "4f66ad9a0b2e8c1d7e3f5a6b9c0d1e2f3a4b5c6d7e8f9a0b1c2d3e4f5a6b7c8d"

func TestRemoveResourceCallsDocker(t *testing.T) {
	cases := []struct {
		typ, ref, want string
	}{
		{ResourceContainer, fullID, "container:" + fullID},
		{ResourceImage, "nginx:1.27", "image:nginx:1.27"},
		{ResourceImage, "registry.example.com:5000/team/app:v2", "image:registry.example.com:5000/team/app:v2"},
		{ResourceImage, fullID, "image:" + fullID},
		{ResourceVolume, "pg_data-1", "volume:pg_data-1"},
		{ResourceNetwork, fullID[:12], "network:" + fullID[:12]},
	}
	for _, tc := range cases {
		f := &fakeRemover{}
		if err := removeResource(context.Background(), f, tc.typ, tc.ref); err != nil {
			t.Fatalf("%s %s: %v", tc.typ, tc.ref, err)
		}
		if len(f.calls) != 1 || f.calls[0] != tc.want {
			t.Fatalf("calls = %v, want [%s]", f.calls, tc.want)
		}
		if f.ctr.Force || f.ctr.RemoveVolumes || f.vol.Force || f.image.Force {
			t.Fatalf("%s removed with force: %+v %+v %+v", tc.typ, f.ctr, f.vol, f.image)
		}
	}
}

func TestRemoveResourceRejectsBadTargets(t *testing.T) {
	cases := []struct{ typ, ref string }{
		{"service", fullID},
		{ResourceContainer, "web"},
		{ResourceContainer, "../../containers/x"},
		{ResourceNetwork, "bridge;rm -rf"},
		{ResourceVolume, "-data"},
		{ResourceVolume, "a/b"},
		{ResourceImage, ""},
		{ResourceImage, "nginx latest"},
		{ResourceImage, "?all=1"},
	}
	for _, tc := range cases {
		f := &fakeRemover{}
		err := removeResource(context.Background(), f, tc.typ, tc.ref)
		if !errors.Is(err, ErrInvalidRemoveTarget) {
			t.Errorf("%s %q: err = %v, want ErrInvalidRemoveTarget", tc.typ, tc.ref, err)
		}
		if len(f.calls) != 0 {
			t.Errorf("%s %q reached Docker: %v", tc.typ, tc.ref, f.calls)
		}
	}
}

func TestRemoveResourceErrors(t *testing.T) {
	f := &fakeRemover{err: fmt.Errorf("wrapped: %w", cerrdefs.ErrNotFound)}
	if err := removeResource(context.Background(), f, ResourceVolume, "gone"); err != nil {
		t.Fatalf("already-removed volume: err = %v, want nil", err)
	}

	conflict := fmt.Errorf("cannot remove container: container is running: %w", cerrdefs.ErrConflict)
	f = &fakeRemover{err: conflict}
	if err := removeResource(context.Background(), f, ResourceContainer, fullID); !errors.Is(err, conflict) {
		t.Fatalf("running container: err = %v, want the Docker error", err)
	}
}
