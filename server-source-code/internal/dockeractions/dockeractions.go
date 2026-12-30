// Package dockeractions starts Docker actions (container updates and image
// pulls) on a host's agent. The HTTP handlers and the policy scheduler both
// use it.
package dockeractions

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"

	"github.com/PatchMon/PatchMon/server-source-code/internal/store"
	"github.com/gorilla/websocket"
)

// ErrAgentOffline means the host's agent is not connected.
var ErrAgentOffline = errors.New("the agent is not connected")

// ErrSendFailed means the action was recorded but could not reach the agent;
// it has been marked failed.
var ErrSendFailed = errors.New("could not send the request to the agent")

// ContainerIDRe matches the Docker container IDs the agent accepts.
var ContainerIDRe = regexp.MustCompile(`^[a-f0-9]{12,64}$`)

// Agents is the part of the agent registry that starting an action needs.
type Agents interface {
	IsConnected(apiID string) bool
	SendMessage(apiID string, messageType int, data []byte) error
}

// Request describes one action for one host.
type Request struct {
	HostID     string
	APIID      string
	Action     string // store.DockerActionUpdateContainer or store.DockerActionPullImage
	Target     string // Docker container ID, or image reference
	TargetName string // container name, or image reference
	// Fields are added to the agent message: container_id or image.
	Fields      map[string]string
	RequestedBy *string // user ID, for a person's request
	PolicyName  *string // policy name, for one a policy's schedule started
	Scheduled   bool    // a Docker update schedule started it
}

// UpdateContainer is the request to update one container.
func UpdateContainer(hostID, apiID, containerID, name string) Request {
	return Request{
		HostID: hostID, APIID: apiID, Action: store.DockerActionUpdateContainer,
		Target: containerID, TargetName: name, Fields: map[string]string{"container_id": containerID},
	}
}

// Fail records an action that could not be started, so that it shows in the
// run history. Nobody was there to see the error of a scheduled one.
func Fail(ctx context.Context, docker *store.DockerStore, req Request, message string) error {
	id, err := docker.CreateAction(ctx, req.HostID, req.Action, req.Target, req.TargetName, req.RequestedBy, req.PolicyName, req.Scheduled)
	if err != nil {
		return err
	}
	_, err = docker.ReportAction(ctx, id, req.HostID, store.DockerActionFailed, message, "")
	return err
}

// Start records the action and sends it to the agent, returning its ID.
// It returns store.ErrDockerActionInProgress when the same target already
// has an open action on the host.
func Start(ctx context.Context, docker *store.DockerStore, agents Agents, req Request) (string, error) {
	if agents == nil || !agents.IsConnected(req.APIID) {
		return "", ErrAgentOffline
	}
	id, err := docker.CreateAction(ctx, req.HostID, req.Action, req.Target, req.TargetName, req.RequestedBy, req.PolicyName, req.Scheduled)
	if err != nil {
		return "", err
	}
	msg := map[string]string{"type": "docker_action", "action_id": id, "action": req.Action}
	for k, v := range req.Fields {
		msg[k] = v
	}
	payload, err := json.Marshal(msg)
	if err == nil {
		err = agents.SendMessage(req.APIID, websocket.TextMessage, payload)
	}
	if err != nil {
		_, _ = docker.ReportAction(context.WithoutCancel(ctx), id, req.HostID, store.DockerActionFailed, "Could not send the request to the agent", "")
		return id, errors.Join(ErrSendFailed, err)
	}
	return id, nil
}
