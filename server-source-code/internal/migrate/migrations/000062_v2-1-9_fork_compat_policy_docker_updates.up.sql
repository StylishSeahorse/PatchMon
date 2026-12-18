-- Fork compatibility; see 000060. Canonical definition: 000068.
ALTER TABLE patch_policies ADD COLUMN IF NOT EXISTS docker_auto_update BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE docker_actions ADD COLUMN IF NOT EXISTS policy_name TEXT;
