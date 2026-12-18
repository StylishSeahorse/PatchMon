-- Docker actions: container updates and image pulls requested from the UI and
-- carried out by the host's agent, which reports progress back.
CREATE TABLE IF NOT EXISTS docker_actions (
    id TEXT PRIMARY KEY,
    host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    action TEXT NOT NULL,
    target TEXT NOT NULL,
    target_name TEXT NOT NULL,
    status TEXT NOT NULL,
    message TEXT,
    output TEXT NOT NULL DEFAULT '',
    requested_by_user_id TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    started_at TIMESTAMP(3),
    completed_at TIMESTAMP(3),
    updated_at TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS docker_actions_host_id_created_at_idx ON docker_actions(host_id, created_at DESC);
CREATE INDEX IF NOT EXISTS docker_actions_created_at_idx ON docker_actions(created_at DESC);
-- One queued or running action per container or image on a host.
CREATE UNIQUE INDEX IF NOT EXISTS docker_actions_one_active_per_target ON docker_actions(host_id, target) WHERE status IN ('queued', 'running');
