package docker

import (
	"context"
	"errors"
	"iter"
	"slices"
	"strings"
	"testing"

	cerrdefs "github.com/containerd/errdefs"
	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"patchmon-agent/internal/integrations/docker/registry"
)

const (
	oldContainerID = "aaaaaaaaaaaa1111111111111111111111111111111111111111111111111111"
	oldImageID     = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	newImageID     = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
)

type fakePull struct {
	msgs []jsonstream.Message
}

func (f *fakePull) Read([]byte) (int, error)   { return 0, nil }
func (f *fakePull) Close() error               { return nil }
func (f *fakePull) Wait(context.Context) error { return nil }
func (f *fakePull) JSONMessages(context.Context) iter.Seq2[jsonstream.Message, error] {
	return func(yield func(jsonstream.Message, error) bool) {
		for _, m := range f.msgs {
			if !yield(m, nil) {
				return
			}
		}
	}
}

// fakeDocker records calls and serves one container and its images.
type fakeDocker struct {
	container container.InspectResponse
	images    map[string]image.InspectResponse // by ID or reference
	pulledTo  string                           // image ID the reference points at after a pull
	pullMsgs  []jsonstream.Message
	pullAuth  string
	pullPlat  []ocispec.Platform

	failCreate, failStart bool

	calls   []string
	created client.ContainerCreateOptions
}

func (f *fakeDocker) ContainerInspect(_ context.Context, id string, _ client.ContainerInspectOptions) (client.ContainerInspectResult, error) {
	f.calls = append(f.calls, "inspect "+id)
	return client.ContainerInspectResult{Container: f.container}, nil
}

func (f *fakeDocker) ImageInspect(_ context.Context, id string, _ ...client.ImageInspectOption) (client.ImageInspectResult, error) {
	img, ok := f.images[id]
	if !ok {
		return client.ImageInspectResult{}, cerrdefs.ErrNotFound
	}
	return client.ImageInspectResult{InspectResponse: img}, nil
}

func (f *fakeDocker) ImagePull(_ context.Context, ref string, opts client.ImagePullOptions) (client.ImagePullResponse, error) {
	f.calls = append(f.calls, "pull "+ref)
	f.pullAuth, f.pullPlat = opts.RegistryAuth, opts.Platforms
	if f.pulledTo != "" {
		img := f.images[f.pulledTo]
		f.images[ref] = img
	}
	return &fakePull{msgs: f.pullMsgs}, nil
}

func (f *fakeDocker) ContainerStop(_ context.Context, id string, _ client.ContainerStopOptions) (client.ContainerStopResult, error) {
	f.calls = append(f.calls, "stop "+shortID(id))
	return client.ContainerStopResult{}, nil
}

func (f *fakeDocker) ContainerRename(_ context.Context, id string, o client.ContainerRenameOptions) (client.ContainerRenameResult, error) {
	name := o.NewName
	if strings.Contains(name, "-patchmon-old-") {
		name = "backup"
	}
	f.calls = append(f.calls, "rename "+shortID(id)+" "+name)
	return client.ContainerRenameResult{}, nil
}

func (f *fakeDocker) ContainerCreate(_ context.Context, o client.ContainerCreateOptions) (client.ContainerCreateResult, error) {
	f.calls = append(f.calls, "create "+o.Name)
	f.created = o
	if f.failCreate {
		return client.ContainerCreateResult{}, errors.New("create failed")
	}
	return client.ContainerCreateResult{ID: "bbbbbbbbbbbb"}, nil
}

func (f *fakeDocker) ContainerStart(_ context.Context, id string, _ client.ContainerStartOptions) (client.ContainerStartResult, error) {
	f.calls = append(f.calls, "start "+shortID(id))
	if f.failStart && id == "bbbbbbbbbbbb" {
		return client.ContainerStartResult{}, errors.New("port already in use")
	}
	return client.ContainerStartResult{}, nil
}

func (f *fakeDocker) ContainerRemove(_ context.Context, id string, _ client.ContainerRemoveOptions) (client.ContainerRemoveResult, error) {
	f.calls = append(f.calls, "remove "+shortID(id))
	return client.ContainerRemoveResult{}, nil
}

func imageWith(id string, cfg ocispec.ImageConfig) image.InspectResponse {
	return image.InspectResponse{
		ID: id, Os: "linux", Architecture: "arm64", Variant: "v8",
		RepoDigests: []string{"nginx@" + id}, // set on every pulled image
		Config:      &dockerspec.DockerOCIImageConfig{ImageConfig: cfg},
	}
}

func newFake(running bool) *fakeDocker {
	port80, _ := network.ParsePort("80/tcp")
	port9000, _ := network.ParsePort("9000/tcp")
	imgCfg := ocispec.ImageConfig{
		Env:          []string{"PATH=/usr/bin", "NGINX_VERSION=1.27.0"},
		Cmd:          []string{"nginx", "-g", "daemon off;"},
		Labels:       map[string]string{"maintainer": "nginx"},
		ExposedPorts: map[string]struct{}{"80/tcp": {}},
		StopSignal:   "SIGQUIT",
	}
	return &fakeDocker{
		container: container.InspectResponse{
			ID:    oldContainerID,
			Name:  "/web",
			Image: oldImageID,
			State: &container.State{Running: running},
			Config: &container.Config{
				Hostname:     oldContainerID[:12],
				Image:        "nginx:1.27",
				Env:          []string{"PATH=/usr/bin", "NGINX_VERSION=1.27.0", "APP_MODE=prod"},
				Cmd:          []string{"nginx", "-g", "daemon off;"},
				Labels:       map[string]string{"maintainer": "nginx", "com.docker.compose.project": "site"},
				ExposedPorts: network.PortSet{port80: {}, port9000: {}},
				StopSignal:   "SIGQUIT",
			},
			HostConfig: &container.HostConfig{NetworkMode: "site_default", RestartPolicy: container.RestartPolicy{Name: "unless-stopped"}},
			NetworkSettings: &container.NetworkSettings{Networks: map[string]*network.EndpointSettings{
				"site_default": {Aliases: []string{"web", oldContainerID[:12]}, NetworkID: "net1", EndpointID: "ep1"},
			}},
		},
		images: map[string]image.InspectResponse{
			oldImageID: imageWith(oldImageID, imgCfg),
			newImageID: imageWith(newImageID, imgCfg),
		},
		pulledTo: newImageID,
		pullMsgs: []jsonstream.Message{
			{ID: "abc", Status: "Downloading"},
			{Status: "Status: Downloaded newer image for nginx:1.27"},
		},
	}
}

func newTestUpdater(f *fakeDocker) (*Updater, *[]string) {
	var log []string
	return &Updater{api: f, Log: func(s string) { log = append(log, s) }}, &log
}

func TestUpdateContainerRecreatesRunningContainer(t *testing.T) {
	f := newFake(true)
	u, log := newTestUpdater(f)
	res, err := u.UpdateContainer(context.Background(), oldContainerID)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Recreated || res.NewContainerID != "bbbbbbbbbbbb" || res.Name != "web" {
		t.Fatalf("result = %+v", res)
	}
	want := []string{
		"inspect " + oldContainerID,
		"pull nginx:1.27",
		"stop aaaaaaaaaaaa",
		"rename aaaaaaaaaaaa backup",
		"create web",
		"start bbbbbbbbbbbb",
		"remove aaaaaaaaaaaa",
	}
	if !slices.Equal(f.calls, want) {
		t.Fatalf("calls\n got %q\nwant %q", f.calls, want)
	}
	if len(f.pullPlat) != 1 || f.pullPlat[0].Architecture != "arm64" || f.pullPlat[0].Variant != "v8" {
		t.Errorf("pull platform = %+v, want the old image's linux/arm64/v8", f.pullPlat)
	}
	if !strings.Contains(strings.Join(*log, "\n"), "Downloaded newer image") {
		t.Errorf("log does not carry the pull summary: %q", *log)
	}
}

func TestUpdateContainerKeepsOnlyContainerSettings(t *testing.T) {
	f := newFake(true)
	u, _ := newTestUpdater(f)
	if _, err := u.UpdateContainer(context.Background(), oldContainerID); err != nil {
		t.Fatal(err)
	}
	c := f.created.Config
	if c.Image != "nginx:1.27" {
		t.Errorf("image = %q", c.Image)
	}
	if c.Hostname != "" {
		t.Errorf("generated hostname %q was carried over", c.Hostname)
	}
	if !slices.Equal(c.Env, []string{"APP_MODE=prod"}) {
		t.Errorf("env = %q, want only the container's own variable", c.Env)
	}
	if c.Cmd != nil || c.StopSignal != "" {
		t.Errorf("image defaults kept: cmd=%q stop=%q", c.Cmd, c.StopSignal)
	}
	if len(c.Labels) != 1 || c.Labels["com.docker.compose.project"] != "site" {
		t.Errorf("labels = %v, want only the compose label", c.Labels)
	}
	if len(c.ExposedPorts) != 1 {
		t.Errorf("exposed ports = %v, want only 9000/tcp", c.ExposedPorts)
	}
	if f.created.HostConfig.RestartPolicy.Name != "unless-stopped" {
		t.Errorf("restart policy lost: %+v", f.created.HostConfig.RestartPolicy)
	}
	ep := f.created.NetworkingConfig.EndpointsConfig["site_default"]
	if ep == nil || !slices.Equal(ep.Aliases, []string{"web"}) || ep.EndpointID != "" {
		t.Errorf("endpoint = %+v, want alias web and no runtime IDs", ep)
	}
}

func TestUpdateContainerAlreadyNewest(t *testing.T) {
	f := newFake(true)
	f.pulledTo = oldImageID
	u, _ := newTestUpdater(f)
	res, err := u.UpdateContainer(context.Background(), oldContainerID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Recreated {
		t.Fatal("recreated a container that already runs the newest image")
	}
	if want := []string{"inspect " + oldContainerID, "pull nginx:1.27"}; !slices.Equal(f.calls, want) {
		t.Fatalf("calls = %q, want %q", f.calls, want)
	}
}

func TestUpdateContainerRecreatesWhenNewerImageAlreadyPulled(t *testing.T) {
	// "Recreate needed": the tag already points at the new image on the host.
	f := newFake(true)
	f.images["nginx:1.27"] = f.images[newImageID]
	u, _ := newTestUpdater(f)
	res, err := u.UpdateContainer(context.Background(), oldContainerID)
	if err != nil || !res.Recreated {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestUpdateContainerLeavesStoppedContainerStopped(t *testing.T) {
	f := newFake(false)
	u, _ := newTestUpdater(f)
	if _, err := u.UpdateContainer(context.Background(), oldContainerID); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "stop ") || strings.HasPrefix(c, "start ") {
			t.Errorf("unexpected %q for a stopped container", c)
		}
	}
}

func TestUpdateContainerRollsBackWhenStartFails(t *testing.T) {
	f := newFake(true)
	f.failStart = true
	u, log := newTestUpdater(f)
	_, err := u.UpdateContainer(context.Background(), oldContainerID)
	if err == nil || !strings.Contains(err.Error(), "port already in use") {
		t.Fatalf("err = %v", err)
	}
	want := []string{
		"inspect " + oldContainerID,
		"pull nginx:1.27",
		"stop aaaaaaaaaaaa",
		"rename aaaaaaaaaaaa backup",
		"create web",
		"start bbbbbbbbbbbb",
		"remove bbbbbbbbbbbb",
		"rename aaaaaaaaaaaa web",
		"start aaaaaaaaaaaa",
	}
	if !slices.Equal(f.calls, want) {
		t.Fatalf("calls\n got %q\nwant %q", f.calls, want)
	}
	if !strings.Contains(strings.Join(*log, "\n"), "Restoring the previous web") {
		t.Errorf("log = %q", *log)
	}
}

func TestUpdateContainerRollsBackWhenCreateFails(t *testing.T) {
	f := newFake(true)
	f.failCreate = true
	u, _ := newTestUpdater(f)
	if _, err := u.UpdateContainer(context.Background(), oldContainerID); err == nil {
		t.Fatal("want an error")
	}
	tail := f.calls[len(f.calls)-2:]
	if want := []string{"rename aaaaaaaaaaaa web", "start aaaaaaaaaaaa"}; !slices.Equal(tail, want) {
		t.Fatalf("calls = %q, want to end with %q", f.calls, want)
	}
}

// builtLocally turns the fixture's images into builds made on this host, with
// the tag pointing at tagged.
func (f *fakeDocker) builtLocally(ref, tagged string) {
	for id, img := range f.images {
		img.Identity = &image.Identity{Build: []image.BuildIdentity{{Ref: "b1"}}}
		f.images[id] = img
	}
	f.container.Config.Image = ref
	f.images[ref] = f.images[tagged]
	f.pulledTo = ""
}

func pulls(calls []string) bool {
	return slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "pull ") })
}

func TestUpdateContainerMovesToRebuiltLocalImageWithoutPulling(t *testing.T) {
	f := newFake(true)
	f.builtLocally("acd-wallboard:latest", newImageID)
	u, _ := newTestUpdater(f)
	res, err := u.UpdateContainer(context.Background(), oldContainerID)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Recreated || !res.LocalBuild {
		t.Fatalf("result = %+v, want recreated on the local build", res)
	}
	if pulls(f.calls) {
		t.Errorf("pulled a locally built image: %q", f.calls)
	}
}

// The containerd image store drops the old image when its tag moves on.
func TestUpdateContainerWhenOldImageIsGone(t *testing.T) {
	f := newFake(true)
	f.images["nginx:1.27"] = f.images[newImageID]
	delete(f.images, oldImageID)
	u, log := newTestUpdater(f)
	res, err := u.UpdateContainer(context.Background(), oldContainerID)
	if err != nil || !res.Recreated {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if !slices.Equal(f.created.Config.Cmd, f.container.Config.Cmd) {
		t.Errorf("command dropped without the old image to compare with: %q", f.created.Config.Cmd)
	}
	if !strings.Contains(strings.Join(*log, "\n"), "no longer on this host") {
		t.Errorf("log does not say so: %q", *log)
	}
}

func TestEnvFromImage(t *testing.T) {
	for name, c := range map[string]struct{ env, image, want []string }{
		"the image's part is recognised":  {[]string{"MODE=prod", "PATH=/bin", "VERSION=1", "GONE=x"}, []string{"PATH=/bin", "VERSION=2"}, []string{"PATH=/bin", "VERSION=1", "GONE=x"}},
		"an override stays the user's":    {[]string{"VERSION=mine", "PATH=/bin"}, []string{"PATH=/bin", "VERSION=2"}, []string{"PATH=/bin"}},
		"another PATH keeps everything":   {[]string{"PATH=/custom", "MODE=prod"}, []string{"PATH=/bin"}, nil},
		"an image without PATH says none": {[]string{"A=1"}, []string{"A=1"}, nil},
	} {
		if got := envFromImage(c.env, c.image); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestUpdateContainerLeavesCurrentLocalBuildAlone(t *testing.T) {
	f := newFake(true)
	f.builtLocally("localhost/quote-reader:prod", oldImageID)
	u, _ := newTestUpdater(f)
	res, err := u.UpdateContainer(context.Background(), oldContainerID)
	if err != nil || res.Recreated || !res.LocalBuild {
		t.Fatalf("res = %+v, err = %v, want untouched local build", res, err)
	}
	if len(f.calls) != 1 {
		t.Errorf("calls = %q, want only the inspect", f.calls)
	}
}

// Older Docker versions do not record that an image was built here. A
// localhost/ name that no registry on the host serves says the same.
func TestUpdateContainerLocalhostNameWithoutRegistry(t *testing.T) {
	for name, c := range map[string]struct {
		err       error
		wantPull  bool
		wantLocal bool
	}{
		"a web app answers": {registry.ErrNotRegistry, false, true},
		"nothing answers":   {registry.ErrUnreachable, false, true},
		"a real registry":   {nil, true, false},
	} {
		f := newFake(true)
		f.container.Config.Image = "localhost/quote-reader:prod"
		f.images["localhost/quote-reader:prod"] = f.images[oldImageID]
		u, _ := newTestUpdater(f)
		u.resolver = resolverFunc(func(registry.Ref) (string, error) { return "sha256:x", c.err })
		res, err := u.UpdateContainer(context.Background(), oldContainerID)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if pulls(f.calls) != c.wantPull || res.LocalBuild != c.wantLocal {
			t.Errorf("%s: pulled = %v, local = %v, want %v, %v", name, pulls(f.calls), res.LocalBuild, c.wantPull, c.wantLocal)
		}
	}
}

type resolverFunc func(registry.Ref) (string, error)

func (f resolverFunc) ManifestDigest(_ context.Context, ref registry.Ref) (string, error) {
	return f(ref)
}

func TestPullImageRefusesLocalBuild(t *testing.T) {
	f := newFake(true)
	f.builtLocally("acd-wallboard:latest", oldImageID)
	u, _ := newTestUpdater(f)
	_, err := u.PullImage(context.Background(), "acd-wallboard:latest")
	if !errors.Is(err, ErrNotUpdatable) || pulls(f.calls) {
		t.Fatalf("err = %v, calls = %q, want a refusal without a pull", err, f.calls)
	}
}

func TestUpdateContainerRefusesPinnedAndIDImages(t *testing.T) {
	for _, ref := range []string{
		"nginx@sha256:3333333333333333333333333333333333333333333333333333333333333333",
		"sha256:3333333333333333333333333333333333333333333333333333333333333333",
	} {
		f := newFake(true)
		f.container.Config.Image = ref
		u, _ := newTestUpdater(f)
		if _, err := u.UpdateContainer(context.Background(), oldContainerID); !errors.Is(err, ErrNotUpdatable) {
			t.Errorf("%s: err = %v, want ErrNotUpdatable", ref, err)
		}
		if len(f.calls) != 1 {
			t.Errorf("%s: calls = %q, want only the inspect", ref, f.calls)
		}
	}
}

func TestUpdateContainerFailsOnPullError(t *testing.T) {
	f := newFake(true)
	f.pullMsgs = []jsonstream.Message{{Error: &jsonstream.Error{Message: "manifest unknown"}}}
	u, _ := newTestUpdater(f)
	_, err := u.UpdateContainer(context.Background(), oldContainerID)
	if err == nil || !strings.Contains(err.Error(), "manifest unknown") {
		t.Fatalf("err = %v", err)
	}
	if slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasPrefix(c, "stop ") }) {
		t.Error("stopped the container after a failed pull")
	}
}

func TestPullImageSendsRegistryLogin(t *testing.T) {
	f := newFake(true)
	f.images["ghcr.io/acme/app:2"] = imageWith(oldImageID, ocispec.ImageConfig{})
	f.pulledTo = newImageID
	var askedHost string
	u := &Updater{api: f, credentials: func(_ context.Context, host string) (registry.Credential, bool) {
		askedHost = host
		return registry.Credential{Username: "bot", Password: "s3cret"}, true
	}}
	res, err := u.PullImage(context.Background(), "ghcr.io/acme/app:2")
	if err != nil {
		t.Fatal(err)
	}
	if askedHost != "ghcr.io" {
		t.Errorf("asked for credentials for %q", askedHost)
	}
	if f.pullAuth == "" {
		t.Error("pull sent no registry login")
	}
	if !res.Changed || res.OldImageID != oldImageID || res.NewImageID != newImageID {
		t.Errorf("result = %+v", res)
	}
}

func TestPullImageRefusesDigestReference(t *testing.T) {
	u, _ := newTestUpdater(newFake(true))
	_, err := u.PullImage(context.Background(), "nginx@sha256:3333333333333333333333333333333333333333333333333333333333333333")
	if !errors.Is(err, ErrNotUpdatable) {
		t.Fatalf("err = %v", err)
	}
}
