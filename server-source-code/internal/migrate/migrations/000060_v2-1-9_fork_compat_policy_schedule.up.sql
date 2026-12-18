-- Fork compatibility. Earlier builds of this fork numbered their own
-- migrations 000059-000062 before upstream claimed 000059, so a database they
-- migrated is stamped with one of those versions. These files give such a
-- database a version to continue from. Every statement is idempotent; the
-- canonical definitions are 000065-000068.
--
-- Upstream's 000059 (job history indexes), which such a database skipped, is
-- repeated in 000065.

ALTER TABLE patch_policies ADD COLUMN IF NOT EXISTS recurrence_cron TEXT;
ALTER TABLE patch_policies ADD COLUMN IF NOT EXISTS recurrence_next_run_at TIMESTAMP(3);
ALTER TABLE patch_policies ADD COLUMN IF NOT EXISTS recurrence_last_run_at TIMESTAMP(3);
CREATE INDEX IF NOT EXISTS patch_policies_recurrence_next_run_at_idx ON patch_policies(recurrence_next_run_at) WHERE recurrence_cron IS NOT NULL;
ALTER TABLE patch_policies ADD COLUMN IF NOT EXISTS auto_reboot BOOLEAN NOT NULL DEFAULT false;
