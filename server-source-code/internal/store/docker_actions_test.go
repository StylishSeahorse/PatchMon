package store

import (
	"errors"
	"testing"
	"time"
)

func TestImageRemoveRef(t *testing.T) {
	cases := []struct {
		repo, tag, id, want string
	}{
		{"nginx", "1.27", "abc", "nginx:1.27"},
		{"registry.example.com:5000/team/app", "v2", "abc", "registry.example.com:5000/team/app:v2"},
		{"nginx", "<none>", "abc", "abc"},
		{"<none>", "<none>", "abc", "abc"},
		{"", "latest", "abc", "abc"},
	}
	for _, tc := range cases {
		if got := ImageRemoveRef(tc.repo, tc.tag, tc.id); got != tc.want {
			t.Errorf("ImageRemoveRef(%q, %q, %q) = %q, want %q", tc.repo, tc.tag, tc.id, got, tc.want)
		}
	}
}

// seedRemovable reports one of each resource type on host h and returns the
// inventory IDs keyed by resource type.
func (p *dockerPG) seedRemovable(h, repo string) map[string]string {
	p.t.Helper()
	p.receive(h, DockerReceivePayload{
		Containers: []DockerReceiveContainer{{
			ContainerID: "c0ffee" + h, Name: "web", ImageName: repo, ImageRepository: repo,
			ImageTag: "1.0", ImageID: "img-web", Status: "exited", State: "exited",
		}},
		Images: []DockerReceiveImage{
			{Repository: repo, Tag: "1.0", ImageID: "img-web", Source: "docker-hub"},
			{Repository: repo + "-old", Tag: "0.9", ImageID: "img-old", Source: "docker-hub"},
		},
		Volumes:   []DockerReceiveVolume{{VolumeID: "data", Name: "data", Driver: "local", Scope: "local"}},
		Networks:  []DockerReceiveNetwork{{NetworkID: "net0" + h, Name: "backend", Driver: "bridge", Scope: "local"}},
		Collected: []string{"containers", "images", "volumes", "networks"},
	})
	ids := map[string]string{}
	ids[DockerResourceContainer] = p.strings(`SELECT id FROM docker_containers WHERE host_id = $1`, h)[0]
	ids[DockerResourceVolume] = p.strings(`SELECT id FROM docker_volumes WHERE host_id = $1`, h)[0]
	ids[DockerResourceNetwork] = p.strings(`SELECT id FROM docker_networks WHERE host_id = $1`, h)[0]
	ids[DockerResourceImage] = p.strings(`SELECT id FROM docker_images WHERE repository = $1`, repo+"-old")[0]
	return ids
}

func TestDockerRemoveTargets(t *testing.T) {
	p := newDockerPG(t)
	repo, hosts := p.hosts(2)
	ids := p.seedRemovable(hosts[0], repo)

	want := map[string]string{
		DockerResourceContainer: "c0ffee" + hosts[0],
		DockerResourceVolume:    "data",
		DockerResourceNetwork:   "net0" + hosts[0],
		DockerResourceImage:     repo + "-old:0.9",
	}
	for typ, ref := range want {
		target, err := p.s.GetRemoveTarget(p.ctx, typ, ids[typ], hosts[0])
		if err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		if target.Ref != ref || target.HostID != hosts[0] || target.ApiID != hosts[0] {
			t.Errorf("%s target = %+v, want ref %q on %s", typ, target, ref, hosts[0])
		}
	}

	// An image is only removable from a host it is on.
	if _, err := p.s.GetRemoveTarget(p.ctx, DockerResourceImage, ids[DockerResourceImage], hosts[1]); !errors.Is(err, ErrDockerResourceNotFound) {
		t.Fatalf("image on other host: err = %v, want ErrDockerResourceNotFound", err)
	}
	if _, err := p.s.GetRemoveTarget(p.ctx, DockerResourceImage, ids[DockerResourceImage], ""); !errors.Is(err, ErrDockerResourceNotFound) {
		t.Fatalf("image without host: err = %v, want ErrDockerResourceNotFound", err)
	}
	if _, err := p.s.GetRemoveTarget(p.ctx, DockerResourceContainer, "missing", ""); !errors.Is(err, ErrDockerResourceNotFound) {
		t.Fatalf("missing container: err = %v, want ErrDockerResourceNotFound", err)
	}
}

func TestDockerCompleteActionRemovesFromInventory(t *testing.T) {
	p := newDockerPG(t)
	repo, hosts := p.hosts(2)
	h := hosts[0]
	ids := p.seedRemovable(h, repo)

	remaining := map[string]string{
		DockerResourceContainer: `SELECT id FROM docker_containers WHERE id = $1`,
		DockerResourceVolume:    `SELECT id FROM docker_volumes WHERE id = $1`,
		DockerResourceNetwork:   `SELECT id FROM docker_networks WHERE id = $1`,
		DockerResourceImage:     `SELECT image_id FROM docker_host_images WHERE image_id = $1`,
	}
	for typ, query := range remaining {
		target, err := p.s.GetRemoveTarget(p.ctx, typ, ids[typ], h)
		if err != nil {
			t.Fatal(err)
		}
		action, err := p.s.CreateRemoveAction(p.ctx, target, "")
		if err != nil {
			t.Fatal(err)
		}
		if action.Status != DockerActionPending {
			t.Fatalf("new action status = %q", action.Status)
		}

		// Another host cannot report on this action.
		if _, err := p.s.CompleteAction(p.ctx, action.ID, hosts[1], true, ""); !errors.Is(err, ErrDockerResourceNotFound) {
			t.Fatalf("%s: other host completed action: err = %v", typ, err)
		}
		if got := p.strings(query, ids[typ]); len(got) != 1 {
			t.Fatalf("%s removed from inventory by another host's report", typ)
		}

		done, err := p.s.CompleteAction(p.ctx, action.ID, h, true, "")
		if err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		if done.Status != DockerActionSucceeded || done.CompletedAt == nil {
			t.Fatalf("%s: completed action = %+v", typ, done)
		}
		if got := p.strings(query, ids[typ]); len(got) != 0 {
			t.Fatalf("%s still in inventory after removal: %v", typ, got)
		}
		if _, err := p.s.CompleteAction(p.ctx, action.ID, h, false, "late"); !errors.Is(err, ErrDockerActionNotPending) {
			t.Fatalf("%s: second report err = %v, want ErrDockerActionNotPending", typ, err)
		}
	}
}

func TestDockerFailedActionKeepsInventory(t *testing.T) {
	p := newDockerPG(t)
	repo, hosts := p.hosts(1)
	h := hosts[0]
	ids := p.seedRemovable(h, repo)

	target, err := p.s.GetRemoveTarget(p.ctx, DockerResourceContainer, ids[DockerResourceContainer], "")
	if err != nil {
		t.Fatal(err)
	}
	action, err := p.s.CreateRemoveAction(p.ctx, target, "")
	if err != nil {
		t.Fatal(err)
	}
	msg := "cannot remove container: container is running"
	done, err := p.s.CompleteAction(p.ctx, action.ID, h, false, msg)
	if err != nil {
		t.Fatal(err)
	}
	if done.Status != DockerActionFailed || done.ErrorMessage == nil || *done.ErrorMessage != msg {
		t.Fatalf("failed action = %+v", done)
	}
	if got := p.strings(`SELECT id FROM docker_containers WHERE id = $1`, ids[DockerResourceContainer]); len(got) != 1 {
		t.Fatal("container left the inventory after a failed removal")
	}
}

func TestDockerActionTimesOut(t *testing.T) {
	p := newDockerPG(t)
	repo, hosts := p.hosts(1)
	h := hosts[0]
	ids := p.seedRemovable(h, repo)

	target, err := p.s.GetRemoveTarget(p.ctx, DockerResourceVolume, ids[DockerResourceVolume], "")
	if err != nil {
		t.Fatal(err)
	}
	action, err := p.s.CreateRemoveAction(p.ctx, target, "")
	if err != nil {
		t.Fatal(err)
	}

	got, err := p.s.getAction(p.ctx, action.ID, action.CreatedAt.Add(DockerActionTimeout-time.Second))
	if err != nil || got.Status != DockerActionPending {
		t.Fatalf("before timeout: %+v, %v", got, err)
	}
	got, err = p.s.getAction(p.ctx, action.ID, action.CreatedAt.Add(DockerActionTimeout+time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != DockerActionFailed || got.ErrorMessage == nil || *got.ErrorMessage != DockerActionTimeoutMessage {
		t.Fatalf("after timeout: %+v", got)
	}
	if _, err := p.s.CompleteAction(p.ctx, action.ID, h, true, ""); !errors.Is(err, ErrDockerActionNotPending) {
		t.Fatalf("report after timeout: err = %v, want ErrDockerActionNotPending", err)
	}
	if _, err := p.s.GetAction(p.ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, ErrDockerResourceNotFound) {
		t.Fatalf("missing action: err = %v", err)
	}
}
