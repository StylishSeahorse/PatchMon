package commands

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"patchmon-agent/internal/client"
	"patchmon-agent/internal/integrations/docker"
	"patchmon-agent/internal/logutil"
)

const (
	dockerActionUpdateContainer = "update_container"
	dockerActionPullImage       = "pull_image"

	dockerActionTimeout     = 30 * time.Minute
	dockerActionPatchWait   = 90 * time.Minute
	maxDockerActionOutput   = 64 << 10
	maxDockerActionImageLen = 512
)

var (
	dockerActionIDRe    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	dockerContainerIDRe = regexp.MustCompile(`^[a-f0-9]{12,64}$`)

	// dockerActionMu runs one Docker action at a time, so two updates never
	// race on the same container or both pull the same image.
	dockerActionMu sync.Mutex

	// dockerActionStatusRetries spaces the attempts to report a status, which
	// can fail while the server restarts, for example when the container being
	// updated is PatchMon itself.
	dockerActionStatusRetries = []time.Duration{0, 5 * time.Second, 15 * time.Second, 45 * time.Second}

	// patchRunPollInterval is how often a Docker action waiting for a patch
	// run checks whether it has finished.
	patchRunPollInterval = 10 * time.Second
)

// dockerActionRequest is a server request to change a container or image.
type dockerActionRequest struct {
	ID          string
	Action      string
	ContainerID string
	Image       string
}

func (r dockerActionRequest) validate() error {
	if !dockerActionIDRe.MatchString(r.ID) {
		return errors.New("invalid action_id")
	}
	switch r.Action {
	case dockerActionUpdateContainer:
		if !dockerContainerIDRe.MatchString(r.ContainerID) {
			return errors.New("invalid container_id")
		}
	case dockerActionPullImage:
		if r.Image == "" || len(r.Image) > maxDockerActionImageLen || strings.ContainsFunc(r.Image, func(c rune) bool { return c <= ' ' || c == 0x7f }) {
			return errors.New("invalid image")
		}
	default:
		return fmt.Errorf("unknown action %q", r.Action)
	}
	return nil
}

// dockerActionLog collects the human-readable steps of an action, capped in size.
type dockerActionLog struct {
	b strings.Builder
}

func (l *dockerActionLog) add(line string) {
	logger.WithField("docker_action", logutil.Sanitize(line)).Info("Docker action step")
	if l.b.Len()+len(line)+1 > maxDockerActionOutput {
		return
	}
	l.b.WriteString(line)
	l.b.WriteByte('\n')
}

func (l *dockerActionLog) String() string { return l.b.String() }

// runDockerAction carries out a Docker action and reports its outcome.
func runDockerAction(ctx context.Context, req dockerActionRequest) {
	dockerActionMu.Lock()
	defer dockerActionMu.Unlock()

	reporter := client.New(cfgManager, logger)
	var log dockerActionLog
	report := func(status, message string) {
		sendDockerActionStatus(ctx, reporter, req.ID, status, message, log.String())
	}
	// A package upgrade can restart the Docker daemon, so never recreate a
	// container while a patch run is in progress on this host.
	if !waitForPatchRuns(ctx, dockerActionPatchWait) {
		report("failed", "A patch run on this host did not finish in time, so the container was left alone")
		return
	}
	// The request may have waited behind other actions. If the server has
	// given up on it meanwhile, leave the container alone: the UI already
	// shows it as failed.
	if open, reached := sendDockerActionStatus(ctx, reporter, req.ID, "running", "", ""); reached && !open {
		logger.WithField("action_id", req.ID).Warn("Docker action is no longer open on the server, skipping it")
		return
	}

	if !cfgManager.IsIntegrationEnabled("docker") {
		report("failed", "The Docker integration is turned off on this host")
		return
	}
	d := docker.New(logger)
	defer func() { _ = d.Close() }()
	updater, err := d.NewUpdater(ctx)
	if err != nil {
		report("failed", "Docker is not available on this host")
		return
	}
	updater.Log = log.add

	actionCtx, cancel := context.WithTimeout(ctx, dockerActionTimeout)
	defer cancel()

	message, err := performDockerAction(actionCtx, updater, req)
	if err != nil {
		log.add("Failed: " + err.Error())
		report("failed", err.Error())
		return
	}
	report("completed", message)

	// Show the new state in PatchMon now rather than at the next check-in and
	// the next scheduled update check.
	go func() {
		uploadDockerInventory(ctx)
		dockerImageCheck.Run(ctx)
	}()
}

// waitForPatchRuns blocks until no patch run is active, or reports false once
// limit passes or ctx ends.
func waitForPatchRuns(ctx context.Context, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	logged := false
	for {
		patchUpdateMu.Lock()
		active := activePatchRuns
		patchUpdateMu.Unlock()
		if active == 0 {
			return true
		}
		if !logged {
			logger.Info("Docker action waiting for the patch run on this host to finish")
			logged = true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(patchRunPollInterval):
		}
	}
}

// dockerUpdater is the part of docker.Updater an action needs.
type dockerUpdater interface {
	UpdateContainer(ctx context.Context, containerID string) (docker.UpdateResult, error)
	PullImage(ctx context.Context, ref string) (docker.PullResult, error)
}

func performDockerAction(ctx context.Context, u dockerUpdater, req dockerActionRequest) (string, error) {
	switch req.Action {
	case dockerActionUpdateContainer:
		res, err := u.UpdateContainer(ctx, req.ContainerID)
		if err != nil {
			return "", err
		}
		if !res.Recreated && res.LocalBuild {
			return fmt.Sprintf("%s already runs the current build of %s, which was built on this host. Rebuild the image to update it", res.Name, res.Image), nil
		}
		if res.LocalBuild {
			return fmt.Sprintf("Moved %s to the current build of %s on this host", res.Name, res.Image), nil
		}
		if !res.Recreated {
			return fmt.Sprintf("%s already runs the newest %s", res.Name, res.Image), nil
		}
		return fmt.Sprintf("Updated %s to the newest %s", res.Name, res.Image), nil
	case dockerActionPullImage:
		res, err := u.PullImage(ctx, req.Image)
		if err != nil {
			return "", err
		}
		if !res.Changed {
			return fmt.Sprintf("%s was already the newest image", res.Reference), nil
		}
		return fmt.Sprintf("Pulled a newer %s; recreate containers using it to run it", res.Reference), nil
	}
	return "", fmt.Errorf("unknown action %q", req.Action)
}

// sendDockerActionStatus reports a status, retrying while the server is
// unreachable. open is whether the server still tracks the action; reached is
// false when no attempt got an answer.
func sendDockerActionStatus(ctx context.Context, c *client.Client, actionID, status, message, output string) (open, reached bool) {
	var err error
	for _, wait := range dockerActionStatusRetries {
		if wait > 0 {
			select {
			case <-ctx.Done():
				return false, false
			case <-time.After(wait):
			}
		}
		sendCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		open, err = c.SendDockerActionStatus(sendCtx, actionID, status, message, output)
		cancel()
		if err == nil {
			return open, true
		}
	}
	logger.WithError(err).WithField("status", status).Warn("Failed to report Docker action status")
	return false, false
}
