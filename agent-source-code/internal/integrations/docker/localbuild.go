package docker

import (
	"context"

	"patchmon-agent/internal/integrations/docker/registry"

	"github.com/moby/moby/api/types/image"
	"github.com/moby/moby/client"
)

// localhostRegistry is the registry host of names like localhost/app:prod.
// Podman gives that prefix to images built on the host and people carry the
// habit over to Docker, so the name alone does not mean a registry exists.
const localhostRegistry = "localhost"

// builtHere reports whether Docker recorded the image as built on this host
// and never pulled or pushed. Docker before API 1.53 does not record this.
func builtHere(id *image.Identity) bool {
	return id != nil && len(id.Build) > 0 && len(id.Pull) == 0
}

// locallyBuilt returns the IDs of the images Docker recorded as built here.
func (d *Integration) locallyBuilt(ctx context.Context, images []image.Summary) map[string]bool {
	out := make(map[string]bool)
	for _, img := range images {
		if len(img.RepoDigests) == 0 || ctx.Err() != nil {
			continue
		}
		ictx, cancel := context.WithTimeout(ctx, containerInspectTimeout)
		res, err := d.client.ImageInspect(ictx, img.ID)
		cancel()
		if err == nil && builtHere(res.Identity) {
			out[img.ID] = true
		}
	}
	return out
}

// isLocalBuild reports whether img, which ref points at, was built on this
// host, so that there is no registry copy to pull.
func (u *Updater) isLocalBuild(ctx context.Context, ref imageRef, img client.ImageInspectResult) bool {
	if len(img.RepoDigests) == 0 || builtHere(img.Identity) {
		return true
	}
	target := registry.ParseRef(ref.Repository, ref.Tag)
	if target.Host != localhostRegistry || u.resolver == nil {
		return false
	}
	_, err := u.resolver.ManifestDigest(ctx, target)
	return err != nil
}
