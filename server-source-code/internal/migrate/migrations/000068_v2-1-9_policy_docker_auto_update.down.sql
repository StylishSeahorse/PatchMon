ALTER TABLE docker_actions DROP COLUMN IF EXISTS policy_name;
ALTER TABLE patch_policies DROP COLUMN IF EXISTS docker_auto_update;
