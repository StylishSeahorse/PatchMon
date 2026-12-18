-- Recurring patch runs: a policy can carry a cron schedule (interpreted in the
-- organisation timezone). When recurrence_next_run_at passes, a patch_all run is
-- created for every host the policy applies to.
ALTER TABLE patch_policies ADD COLUMN IF NOT EXISTS recurrence_cron TEXT;
ALTER TABLE patch_policies ADD COLUMN IF NOT EXISTS recurrence_next_run_at TIMESTAMP(3);
ALTER TABLE patch_policies ADD COLUMN IF NOT EXISTS recurrence_last_run_at TIMESTAMP(3);

CREATE INDEX IF NOT EXISTS patch_policies_recurrence_next_run_at_idx ON patch_policies(recurrence_next_run_at) WHERE recurrence_cron IS NOT NULL;

-- Databases migrated by earlier builds of this fork are stamped with 000059-
-- 000062 from the fork's old numbering and so never ran upstream's 000059.
-- Repeat its job history indexes here, where every such database passes.
CREATE INDEX IF NOT EXISTS idx_job_history_host_id_created_at
    ON job_history (host_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_job_history_job_id_created_at
    ON job_history (job_id, created_at DESC);
