-- Scheduled runs of a policy can also update the Docker containers on its
-- hosts that have a newer image, and Docker actions record the policy that
-- started them.
ALTER TABLE patch_policies ADD COLUMN IF NOT EXISTS docker_auto_update BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE docker_actions ADD COLUMN IF NOT EXISTS policy_name TEXT;
