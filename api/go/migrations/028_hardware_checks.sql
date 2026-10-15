BEGIN;
ALTER TABLE checks_check ADD COLUMN IF NOT EXISTS hardware_config jsonb NOT NULL DEFAULT '{}'::jsonb;
CREATE UNIQUE INDEX IF NOT EXISTS checks_hardware_agent_kind ON checks_check(agent_id,(hardware_config->>'kind')) WHERE check_type='hardware' AND agent_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS checks_hardware_policy_kind ON checks_check(policy_id,(hardware_config->>'kind')) WHERE check_type='hardware' AND policy_id IS NOT NULL;
COMMIT;
