package docker

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

// Resource types the server may ask the agent to remove.
const (
	ResourceContainer = "container"
	ResourceImage     = "image"
	ResourceVolume    = "volume"
	ResourceNetwork   = "network"
)

// ErrInvalidRemoveTarget is returned for a resource type or reference the
// agent will not pass to Docker.
var ErrInvalidRemoveTarget = errors.New("invalid Docker remove target")

var (
	// Container and network IDs as the agent reports them: full or short hex.
	dockerHexIDPattern = regexp.MustCompile(`^[a-f0-9]{12,64}$`)
	// Docker's own rule for volume names.
	dockerVolumeNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)
	// repository:tag, repository@digest, or an image ID.
	dockerImageRefPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.\-/:@]{0,511}$`)
)

// ValidateRemoveTarget checks a resource type and reference received from
// the server before anything reaches the Docker API.
func ValidateRemoveTarget(resourceType, ref string) error {
	var ok bool
	switch resourceType {
	case ResourceContainer, ResourceNetwork:
		ok = dockerHexIDPattern.MatchString(ref)
	case ResourceVolume:
		ok = dockerVolumeNamePattern.MatchString(ref)
	case ResourceImage:
		ok = dockerImageRefPattern.MatchString(ref)
	default:
		return fmt.Errorf("%w: unknown resource type %q", ErrInvalidRemoveTarget, resourceType)
	}
	if !ok {
		return fmt.Errorf("%w: invalid %s reference", ErrInvalidRemoveTarget, resourceType)
	}
	return nil
}

// resourceRemover is the part of the Docker client used to remove resources.
type resourceRemover interface {
	ContainerRemove(ctx context.Context, containerID string, options client.ContainerRemoveOptions) (client.ContainerRemoveResult, error)
	ImageRemove(ctx context.Context, imageID string, options client.ImageRemoveOptions) (client.ImageRemoveResult, error)
	VolumeRemove(ctx context.Context, volumeID string, options client.VolumeRemoveOptions) (client.VolumeRemoveResult, error)
	NetworkRemove(ctx context.Context, networkID string, options client.NetworkRemoveOptions) (client.NetworkRemoveResult, error)
}

// RemoveResource removes one container, image, volume or network, like
// docker rm / rmi / volume rm / network rm without --force: Docker refuses to
// remove a running container, an image a container uses, a volume in use or
// a network with containers attached, and that error is returned. A resource
// that is already gone counts as removed.
func (d *Integration) RemoveResource(ctx context.Context, resourceType, ref string) error {
	if err := ValidateRemoveTarget(resourceType, ref); err != nil {
		return err
	}
	if d.client == nil && !d.IsAvailable() {
		return ErrDockerUnavailable
	}
	return removeResource(ctx, d.client, resourceType, ref)
}

func removeResource(ctx context.Context, r resourceRemover, resourceType, ref string) error {
	if err := ValidateRemoveTarget(resourceType, ref); err != nil {
		return err
	}
	var err error
	switch resourceType {
	case ResourceContainer:
		_, err = r.ContainerRemove(ctx, ref, client.ContainerRemoveOptions{})
	case ResourceImage:
		_, err = r.ImageRemove(ctx, ref, client.ImageRemoveOptions{PruneChildren: true})
	case ResourceVolume:
		_, err = r.VolumeRemove(ctx, ref, client.VolumeRemoveOptions{})
	case ResourceNetwork:
		_, err = r.NetworkRemove(ctx, ref, client.NetworkRemoveOptions{})
	}
	if cerrdefs.IsNotFound(err) {
		return nil
	}
	return err
}
