package docker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"patchmon-agent/internal/integrations/docker/registry"
	"patchmon-agent/internal/pkgversion"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	registrytypes "github.com/moby/moby/api/types/registry"
	"github.com/moby/moby/client"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// ErrNotUpdatable is returned for a container whose image cannot be pulled by
// name: it refers to its image by ID or by a pinned digest.
var ErrNotUpdatable = errors.New("container cannot be updated")

// updateAPI is the part of the Docker client that pulling and recreating need.
type updateAPI interface {
	ContainerInspect(ctx context.Context, containerID string, options client.ContainerInspectOptions) (client.ContainerInspectResult, error)
	ImageInspect(ctx context.Context, imageID string, inspectOpts ...client.ImageInspectOption) (client.ImageInspectResult, error)
	ImagePull(ctx context.Context, refStr string, options client.ImagePullOptions) (client.ImagePullResponse, error)
	ContainerStop(ctx context.Context, containerID string, options client.ContainerStopOptions) (client.ContainerStopResult, error)
	ContainerRename(ctx context.Context, containerID string, options client.ContainerRenameOptions) (client.ContainerRenameResult, error)
	ContainerCreate(ctx context.Context, options client.ContainerCreateOptions) (client.ContainerCreateResult, error)
	ContainerStart(ctx context.Context, containerID string, options client.ContainerStartOptions) (client.ContainerStartResult, error)
	ContainerRemove(ctx context.Context, containerID string, options client.ContainerRemoveOptions) (client.ContainerRemoveResult, error)
}

// credentialLookup finds the host's `docker login` credential for a registry host.
type credentialLookup func(ctx context.Context, host string) (registry.Credential, bool)

// Updater pulls images and recreates containers on their newer image.
// Log receives one human-readable line per step.
type Updater struct {
	api         updateAPI
	credentials credentialLookup
	resolver    manifestResolver
	Log         func(string)
}

// NewUpdater returns an Updater for the integration's Docker connection, using
// the registry logins in the host's Docker config for pulls.
func (d *Integration) NewUpdater(ctx context.Context) (*Updater, error) {
	if d.client == nil && !d.IsAvailable() {
		return nil, ErrDockerUnavailable
	}
	reg := d.registryClient(ctx, pkgversion.Version)
	return &Updater{api: d.client, credentials: reg.Credentials, resolver: reg, Log: func(string) {}}, nil
}

func (u *Updater) logf(format string, args ...any) {
	if u.Log != nil {
		u.Log(fmt.Sprintf(format, args...))
	}
}

// PullResult describes a pull.
type PullResult struct {
	Reference  string
	OldImageID string // "" when the image was not on the host
	NewImageID string
	Changed    bool // the reference now points at a different image
}

// PullImage pulls ref, keeping the platform of any copy already on the host.
func (u *Updater) PullImage(ctx context.Context, ref string) (PullResult, error) {
	parsed := parseImageRef(ref)
	if !parsed.isNamed() || parsed.IDOnly {
		return PullResult{}, fmt.Errorf("%w: %q is not an image name", ErrNotUpdatable, ref)
	}
	if parsed.Digest != "" {
		return PullResult{}, fmt.Errorf("%w: %q is pinned to a digest, so there is nothing newer to pull", ErrNotUpdatable, ref)
	}
	pullRef := repoTagKey(parsed.Repository, parsed.Tag)

	res := PullResult{Reference: pullRef}
	var platform *ocispec.Platform
	if old, err := u.api.ImageInspect(ctx, pullRef); err == nil {
		if u.isLocalBuild(ctx, parsed, old) {
			return res, fmt.Errorf("%w: %s was built on this host, so there is no registry copy to pull. Rebuild it to change it", ErrNotUpdatable, pullRef)
		}
		res.OldImageID = old.ID
		if old.Os != "" && old.Architecture != "" {
			platform = &ocispec.Platform{OS: old.Os, Architecture: old.Architecture, Variant: old.Variant}
		}
	}
	return u.pull(ctx, pullRef, platform, res)
}

func (u *Updater) pull(ctx context.Context, pullRef string, platform *ocispec.Platform, res PullResult) (PullResult, error) {
	opts := client.ImagePullOptions{RegistryAuth: u.registryAuth(ctx, pullRef)}
	if platform != nil {
		opts.Platforms = []ocispec.Platform{*platform}
	}
	u.logf("Pulling %s", pullRef)
	resp, err := u.api.ImagePull(ctx, pullRef, opts)
	if err != nil {
		return res, fmt.Errorf("pull %s: %w", pullRef, err)
	}
	defer func() { _ = resp.Close() }()
	var last string
	for msg, err := range resp.JSONMessages(ctx) {
		if err != nil {
			return res, fmt.Errorf("pull %s: %w", pullRef, err)
		}
		if msg.Error != nil {
			return res, fmt.Errorf("pull %s: %s", pullRef, msg.Error.Message)
		}
		// Layer progress lines carry an ID; the summary lines at the end do not.
		if msg.ID == "" && msg.Status != "" {
			last = msg.Status
		}
	}
	if last != "" {
		u.logf("%s", last)
	}

	img, err := u.api.ImageInspect(ctx, pullRef)
	if err != nil {
		return res, fmt.Errorf("inspect %s after pull: %w", pullRef, err)
	}
	res.NewImageID = img.ID
	res.Changed = res.OldImageID != res.NewImageID
	if res.Changed {
		u.logf("%s now points at %s", pullRef, shortID(res.NewImageID))
	} else {
		u.logf("%s is already the newest image (%s)", pullRef, shortID(res.NewImageID))
	}
	return res, nil
}

// registryAuth is the X-Registry-Auth value for ref's registry, or "" to pull anonymously.
func (u *Updater) registryAuth(ctx context.Context, ref string) string {
	if u.credentials == nil {
		return ""
	}
	parsed := parseImageRef(ref)
	host := registry.ParseRef(parsed.Repository, parsed.Tag).Host
	cred, ok := u.credentials(ctx, host)
	if !ok {
		return ""
	}
	b, err := json.Marshal(registrytypes.AuthConfig{
		Username:      cred.Username,
		Password:      cred.Password,
		IdentityToken: cred.IdentityToken,
		ServerAddress: host,
	})
	if err != nil {
		return ""
	}
	return base64.URLEncoding.EncodeToString(b)
}

// UpdateResult describes a container update.
type UpdateResult struct {
	Name           string
	Image          string
	OldContainerID string
	NewContainerID string // "" when nothing needed to change
	Recreated      bool
	LocalBuild     bool // the image was built on this host, so nothing was pulled
}

// UpdateContainer pulls the image a container was started from and, when the
// container is not already running the newest copy, recreates it with the
// same settings on that image. An image built on this host is not pulled: the
// container moves to the host's current build of it. The old container is kept until the new one
// has started, and restored if anything goes wrong.
func (u *Updater) UpdateContainer(ctx context.Context, containerID string) (UpdateResult, error) {
	inspected, err := u.api.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{})
	if err != nil {
		return UpdateResult{}, fmt.Errorf("inspect container: %w", err)
	}
	old := inspected.Container
	if old.Config == nil || old.HostConfig == nil {
		return UpdateResult{}, errors.New("inspect container: incomplete response from Docker")
	}
	name := strings.TrimPrefix(old.Name, "/")
	res := UpdateResult{Name: name, Image: old.Config.Image, OldContainerID: old.ID}

	parsed := parseImageRef(old.Config.Image)
	switch {
	case !parsed.isNamed() || parsed.IDOnly:
		return res, fmt.Errorf("%w: %s was started from image ID %s, not a name", ErrNotUpdatable, name, old.Config.Image)
	case parsed.Digest != "":
		return res, fmt.Errorf("%w: %s uses a pinned digest (%s)", ErrNotUpdatable, name, old.Config.Image)
	}
	pullRef := repoTagKey(parsed.Repository, parsed.Tag)
	res.Image = pullRef

	// Docker's containerd image store deletes an image once its tag moves on,
	// even while a container runs on it.
	oldImage, err := u.api.ImageInspect(ctx, old.Image)
	oldImageGone := cerrdefs.IsNotFound(err)
	if err != nil && !oldImageGone {
		return res, fmt.Errorf("inspect current image: %w", err)
	}
	var platform *ocispec.Platform
	if oldImage.Os != "" && oldImage.Architecture != "" {
		platform = &ocispec.Platform{OS: oldImage.Os, Architecture: oldImage.Architecture, Variant: oldImage.Variant}
	}
	pulled := PullResult{Reference: pullRef, OldImageID: old.Image}
	current, err := u.api.ImageInspect(ctx, pullRef)
	switch {
	case err == nil && u.isLocalBuild(ctx, parsed, current):
		res.LocalBuild = true
		pulled.NewImageID = current.ID
		u.logf("%s was built on this host, so there is nothing to pull; using the build here (%s)", pullRef, shortID(current.ID))
	case err != nil && len(oldImage.RepoDigests) > 0 && u.isLocalBuild(ctx, parsed, oldImage):
		return res, fmt.Errorf("%w: %s was built on this host and is no longer tagged here. Rebuild it, then update %s", ErrNotUpdatable, pullRef, name)
	default:
		if pulled, err = u.pull(ctx, pullRef, platform, pulled); err != nil {
			return res, err
		}
	}
	if pulled.NewImageID == old.Image {
		u.logf("%s already runs the newest image, nothing to recreate", name)
		return res, nil
	}

	var imageConfig *ocispec.ImageConfig
	if oldImage.Config != nil {
		imageConfig = &oldImage.Config.ImageConfig
	}
	if oldImageGone {
		u.logf("The image %s runs on is no longer on this host, so some of its defaults cannot be told apart from the container's own settings", name)
		if next, err := u.api.ImageInspect(ctx, pulled.NewImageID); err == nil && next.Config != nil {
			imageConfig = &ocispec.ImageConfig{Env: envFromImage(old.Config.Env, next.Config.Env)}
			if !slices.Equal(old.Config.Cmd, next.Config.Cmd) || !slices.Equal(old.Config.Entrypoint, next.Config.Entrypoint) {
				u.logf("Keeping the container's command %q %q; the new image's is %q %q. If the image's command changed, recreate the container yourself to pick it up", old.Config.Entrypoint, old.Config.Cmd, next.Config.Entrypoint, next.Config.Cmd)
			}
		}
	}
	config := recreateConfig(old.Config, imageConfig, old.ID, pullRef)
	hostConfig := *old.HostConfig
	netConfig := recreateNetworking(old.HostConfig.NetworkMode, old.NetworkSettings, old.ID)
	wasRunning := old.State != nil && (old.State.Running || old.State.Restarting)

	if wasRunning {
		u.logf("Stopping %s", name)
		if _, err := u.api.ContainerStop(ctx, old.ID, client.ContainerStopOptions{}); err != nil {
			return res, fmt.Errorf("stop %s: %w", name, err)
		}
	}
	backupName := fmt.Sprintf("%s-patchmon-old-%d", name, time.Now().Unix())
	if _, err := u.api.ContainerRename(ctx, old.ID, client.ContainerRenameOptions{NewName: backupName}); err != nil {
		u.restart(old.ID, name, wasRunning)
		return res, fmt.Errorf("rename %s out of the way: %w", name, err)
	}

	u.logf("Creating %s on %s", name, shortID(pulled.NewImageID))
	created, err := u.api.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name:             name,
		Config:           config,
		HostConfig:       &hostConfig,
		NetworkingConfig: netConfig,
		Platform:         platform,
	})
	if err != nil {
		u.rollback(old.ID, backupName, name, "", wasRunning)
		return res, fmt.Errorf("create %s: %w", name, err)
	}
	if wasRunning {
		u.logf("Starting %s", name)
		if _, err := u.api.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
			u.rollback(old.ID, backupName, name, created.ID, wasRunning)
			return res, fmt.Errorf("start %s: %w", name, err)
		}
	}

	res.NewContainerID = created.ID
	res.Recreated = true
	if _, err := u.api.ContainerRemove(ctx, old.ID, client.ContainerRemoveOptions{}); err != nil {
		u.logf("Updated %s, but could not remove the old container %s: %v", name, backupName, err)
		return res, nil
	}
	u.logf("Updated %s to %s", name, shortID(pulled.NewImageID))
	return res, nil
}

// rollback removes a half-made replacement and puts the old container back.
// It runs on its own context so a cancelled update still restores the service.
func (u *Updater) rollback(oldID, backupName, name, newID string, wasRunning bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	u.logf("Restoring the previous %s", name)
	if newID != "" {
		if _, err := u.api.ContainerRemove(ctx, newID, client.ContainerRemoveOptions{Force: true}); err != nil {
			u.logf("Could not remove the new container: %v", err)
		}
	}
	if _, err := u.api.ContainerRename(ctx, oldID, client.ContainerRenameOptions{NewName: name}); err != nil {
		u.logf("Could not rename %s back to %s: %v", backupName, name, err)
	}
	u.restart(oldID, name, wasRunning)
}

func (u *Updater) restart(id, name string, wasRunning bool) {
	if !wasRunning {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := u.api.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		u.logf("Could not start the previous %s again: %v", name, err)
	}
}

// recreateConfig is the old container's config for the new image. Values the
// old container only had because its image set them are dropped, so the new
// image's defaults (its PATH, CMD, labels and so on) apply instead of the old
// ones being frozen in. Values set on the container itself are kept.
func recreateConfig(old *container.Config, oldImage *ocispec.ImageConfig, oldID, image string) *container.Config {
	c := *old
	c.Image = image
	// Docker sets the hostname to the short container ID unless one was given.
	if len(oldID) >= 12 && c.Hostname == oldID[:12] {
		c.Hostname = ""
	}
	if oldImage == nil {
		return &c
	}
	c.Env = withoutItems(old.Env, oldImage.Env)
	if slices.Equal(old.Cmd, oldImage.Cmd) {
		c.Cmd = nil
	}
	if slices.Equal(old.Entrypoint, oldImage.Entrypoint) {
		c.Entrypoint = nil
	}
	if old.WorkingDir == oldImage.WorkingDir {
		c.WorkingDir = ""
	}
	if old.User == oldImage.User {
		c.User = ""
	}
	if old.StopSignal == oldImage.StopSignal {
		c.StopSignal = ""
	}
	if old.Labels != nil {
		c.Labels = map[string]string{}
		for k, v := range old.Labels {
			if iv, ok := oldImage.Labels[k]; !ok || iv != v {
				c.Labels[k] = v
			}
		}
	}
	if old.ExposedPorts != nil {
		c.ExposedPorts = network.PortSet{}
		for p := range old.ExposedPorts {
			if _, fromImage := oldImage.ExposedPorts[p.String()]; !fromImage {
				c.ExposedPorts[p] = struct{}{}
			}
		}
	}
	if old.Volumes != nil {
		c.Volumes = map[string]struct{}{}
		for v := range old.Volumes {
			if _, fromImage := oldImage.Volumes[v]; !fromImage {
				c.Volumes[v] = struct{}{}
			}
		}
	}
	return &c
}

// envFromImage returns the part of a container's environment that came from
// its image, for when that image is gone. Docker lists the variables given to
// the container first and then the image's, which start with PATH. It returns
// nothing when PATH does not match the new image's, as the container may then
// have set it itself.
func envFromImage(env, newImageEnv []string) []string {
	if len(newImageEnv) == 0 || !strings.HasPrefix(newImageEnv[0], "PATH=") {
		return nil
	}
	i := slices.Index(env, newImageEnv[0])
	if i < 0 {
		return nil
	}
	return env[i:]
}

func withoutItems(list, remove []string) []string {
	var out []string
	for _, v := range list {
		if !slices.Contains(remove, v) {
			out = append(out, v)
		}
	}
	return out
}

// recreateNetworking reconnects the new container to the old one's networks
// with the settings a user can give (static IPs, aliases, links, driver
// options), leaving out what Docker assigned at runtime.
func recreateNetworking(mode container.NetworkMode, settings *container.NetworkSettings, oldID string) *network.NetworkingConfig {
	if settings == nil || len(settings.Networks) == 0 || mode.IsHost() || mode.IsNone() || mode.IsContainer() {
		return nil
	}
	cfg := &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{}}
	for name, ep := range settings.Networks {
		if ep == nil {
			continue
		}
		var aliases []string
		for _, a := range ep.Aliases {
			if len(oldID) >= 12 && a == oldID[:12] {
				continue
			}
			aliases = append(aliases, a)
		}
		cfg.EndpointsConfig[name] = &network.EndpointSettings{
			IPAMConfig: ep.IPAMConfig,
			Links:      ep.Links,
			Aliases:    aliases,
			DriverOpts: ep.DriverOpts,
			GwPriority: ep.GwPriority,
		}
	}
	return cfg
}
