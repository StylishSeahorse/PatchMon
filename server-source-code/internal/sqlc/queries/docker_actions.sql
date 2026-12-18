-- name: CreateDockerAction :one
INSERT INTO docker_actions (id, host_id, action, resource_type, inventory_id, resource_ref, resource_name, status, requested_by, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending', $8, $9, $9)
RETURNING *;

-- name: GetDockerAction :one
SELECT * FROM docker_actions WHERE id = $1;

-- name: FinishDockerAction :one
-- Moves a pending action to a final status. Returns no row if the action is
-- not pending (or, when host_id is given, belongs to another host).
UPDATE docker_actions
SET status = sqlc.arg(status), error_message = sqlc.narg(error_message), updated_at = sqlc.arg(now), completed_at = sqlc.arg(now)
WHERE id = sqlc.arg(id)
  AND status = 'pending'
  AND (sqlc.narg(host_id)::text IS NULL OR host_id = sqlc.narg(host_id))
RETURNING *;

-- name: GetContainerRemoveTarget :one
SELECT dc.id, dc.host_id, dc.container_id AS ref, dc.name, h.api_id
FROM docker_containers dc JOIN hosts h ON h.id = dc.host_id
WHERE dc.id = $1;

-- name: GetVolumeRemoveTarget :one
SELECT dv.id, dv.host_id, dv.volume_id AS ref, dv.name, h.api_id
FROM docker_volumes dv JOIN hosts h ON h.id = dv.host_id
WHERE dv.id = $1;

-- name: GetNetworkRemoveTarget :one
SELECT dn.id, dn.host_id, dn.network_id AS ref, dn.name, h.api_id
FROM docker_networks dn JOIN hosts h ON h.id = dn.host_id
WHERE dn.id = $1;

-- name: GetImageRemoveTarget :one
-- The image must be linked to the host, either as a host image or through
-- one of the host's containers.
SELECT di.id, h.id AS host_id, di.repository, di.tag, di.image_id, h.api_id
FROM docker_images di JOIN hosts h ON h.id = sqlc.arg(host_id)
WHERE di.id = sqlc.arg(image_id)
  AND (EXISTS (SELECT 1 FROM docker_host_images dhi WHERE dhi.image_id = di.id AND dhi.host_id = h.id)
    OR EXISTS (SELECT 1 FROM docker_containers dc WHERE dc.image_id = di.id AND dc.host_id = h.id));

-- name: DeleteDockerHostImage :exec
DELETE FROM docker_host_images WHERE host_id = $1 AND image_id = $2;

-- name: DeleteDockerImageCheck :exec
DELETE FROM docker_image_checks WHERE host_id = $1 AND image_id = $2;

-- name: DeleteContainerOnHost :exec
DELETE FROM docker_containers WHERE id = $1 AND host_id = $2;

-- name: DeleteVolumeOnHost :exec
DELETE FROM docker_volumes WHERE id = $1 AND host_id = $2;

-- name: DeleteNetworkOnHost :exec
DELETE FROM docker_networks WHERE id = $1 AND host_id = $2;
