-- name: CreateDockerUpdateSchedule :exec
INSERT INTO docker_update_schedules (id, host_id, container_names, recurrence_cron, next_run_at, created_by_user_id)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: ListDockerUpdateSchedules :many
SELECT s.*, COALESCE(NULLIF(h.friendly_name, ''), h.hostname, '')::text AS host_name, u.username AS created_by_username
FROM docker_update_schedules s
JOIN hosts h ON h.id = s.host_id
LEFT JOIN users u ON u.id = s.created_by_user_id
WHERE (sqlc.narg('host_id')::text IS NULL OR s.host_id = sqlc.narg('host_id'))
ORDER BY s.next_run_at ASC;

-- name: DeleteDockerUpdateSchedule :execrows
DELETE FROM docker_update_schedules WHERE id = $1;

-- name: ListDueDockerUpdateSchedules :many
SELECT * FROM docker_update_schedules WHERE next_run_at <= $1 ORDER BY next_run_at ASC;

-- name: AdvanceDockerUpdateSchedule :execrows
-- Compare-and-swap on the occurrence so only one worker runs it.
UPDATE docker_update_schedules
SET next_run_at = sqlc.arg('next_run_at'), last_run_at = sqlc.arg('last_run_at')
WHERE id = sqlc.arg('id') AND next_run_at = sqlc.arg('expected_next_run_at');

-- name: FinishOneTimeDockerUpdateSchedule :execrows
DELETE FROM docker_update_schedules WHERE id = $1 AND next_run_at = $2 AND recurrence_cron IS NULL;
