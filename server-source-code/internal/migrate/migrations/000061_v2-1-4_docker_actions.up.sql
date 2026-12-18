-- Actions PatchMon asks an agent to carry out on its Docker host (for now,
-- removing a container, image, volume or network). The agent reports the
-- outcome to POST /api/v1/docker/actions/{id}/status.
CREATE TABLE IF NOT EXISTS docker_actions (
    id TEXT PRIMARY KEY,
    host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    action TEXT NOT NULL,
    resource_type TEXT NOT NULL,
    inventory_id TEXT NOT NULL,
    resource_ref TEXT NOT NULL,
    resource_name TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending',
    error_message TEXT,
    requested_by TEXT,
    created_at TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    completed_at TIMESTAMP(3)
);

CREATE INDEX IF NOT EXISTS docker_actions_host_id_idx ON docker_actions(host_id);
