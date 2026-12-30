-- name: CreateDockerAction :exec
INSERT INTO docker_actions (id, host_id, action, target, target_name, status, requested_by_user_id, policy_name, scheduled, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, 'queued', $6, $7, $8, NOW(), NOW());

-- name: ListDockerActions :many
SELECT da.id, da.host_id, da.action, da.target, da.target_name, da.status, da.message, da.output,
       da.created_at, da.started_at, da.completed_at, da.policy_name, da.scheduled,
       COALESCE(NULLIF(h.friendly_name, ''), h.hostname, '')::text AS host_name,
       u.username AS requested_by_username
FROM docker_actions da
JOIN hosts h ON h.id = da.host_id
LEFT JOIN users u ON u.id = da.requested_by_user_id
WHERE (sqlc.narg('host_id')::text IS NULL OR da.host_id = sqlc.narg('host_id'))
  AND (sqlc.narg('ids')::text[] IS NULL OR da.id = ANY(sqlc.narg('ids')::text[]))
  AND (sqlc.narg('active_only')::boolean IS NOT TRUE OR da.status IN ('queued', 'running'))
ORDER BY da.created_at DESC
LIMIT sqlc.arg('row_limit');

-- name: MarkDockerActionRunning :execrows
UPDATE docker_actions
SET status = 'running', started_at = NOW(), updated_at = NOW()
WHERE id = $1 AND host_id = $2 AND status = 'queued';

-- name: FinishDockerAction :execrows
UPDATE docker_actions
SET status = sqlc.arg('status'), message = sqlc.narg('message'), output = sqlc.arg('output'),
    started_at = COALESCE(started_at, NOW()), completed_at = NOW(), updated_at = NOW()
WHERE id = sqlc.arg('id') AND host_id = sqlc.arg('host_id') AND status IN ('queued', 'running');

-- name: FailStaleDockerActions :exec
-- An agent that is offline, or older than Docker actions, never picks a request up.
UPDATE docker_actions
SET status = 'failed',
    message = CASE WHEN status = 'queued'
        THEN 'The agent did not pick this up. It may be offline, or older than the release that added Docker updates.'
        ELSE 'The agent stopped reporting progress before this finished.' END,
    completed_at = NOW(), updated_at = NOW()
WHERE (status = 'queued' AND created_at < sqlc.arg('queued_before'))
   OR (status = 'running' AND COALESCE(started_at, created_at) < sqlc.arg('running_before'));

-- name: CountDockerActionsByStatus :many
SELECT status, COUNT(*)::int AS count FROM docker_actions GROUP BY status;

-- name: CountDockerActions :one
SELECT COUNT(*) FROM docker_actions
WHERE (sqlc.arg('host_id')::text = '' OR host_id = sqlc.arg('host_id'))
  AND (
    sqlc.arg('status')::text = ''
    OR (sqlc.arg('status')::text = 'active' AND status IN ('queued', 'running'))
    OR (sqlc.arg('status')::text <> 'active' AND status = sqlc.arg('status'))
  );
