-- Docker updates scheduled for chosen containers on a host, once or repeating.
-- Containers are named, not referenced: recreating one gives it a new ID.
CREATE TABLE IF NOT EXISTS docker_update_schedules (
    id TEXT PRIMARY KEY,
    host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    container_names TEXT[] NOT NULL,
    recurrence_cron TEXT,
    next_run_at TIMESTAMP(3) NOT NULL,
    last_run_at TIMESTAMP(3),
    created_by_user_id TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS docker_update_schedules_host_id_idx ON docker_update_schedules(host_id);
CREATE INDEX IF NOT EXISTS docker_update_schedules_next_run_at_idx ON docker_update_schedules(next_run_at);

-- Set on actions a schedule started; requested_by is then who made the schedule.
ALTER TABLE docker_actions ADD COLUMN IF NOT EXISTS scheduled BOOLEAN NOT NULL DEFAULT false;
