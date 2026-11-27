-- Historical dispatches stay on protocol 0 and cannot gain execution evidence.
ALTER TABLE qdt_task_dispatch
 ADD COLUMN IF NOT EXISTS execution_protocol integer NOT NULL DEFAULT 0,
 ADD COLUMN IF NOT EXISTS started_at timestamptz,
 ADD COLUMN IF NOT EXISTS task_finished_at timestamptz,
 ADD COLUMN IF NOT EXISTS task_retcode bigint,
 ADD COLUMN IF NOT EXISTS result_hash text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS execution_deadline timestamptz,
 ADD COLUMN IF NOT EXISTS verification_started_at timestamptz,
 ADD COLUMN IF NOT EXISTS verification_hash text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS verified_at timestamptz,
 ADD COLUMN IF NOT EXISTS verification_status text NOT NULL DEFAULT '';
ALTER TABLE qdt_task_dispatch DROP CONSTRAINT IF EXISTS qdt_task_dispatch_state_check;
ALTER TABLE qdt_task_dispatch ADD CONSTRAINT qdt_task_dispatch_state_check
 CHECK(state IN ('pending','claimed','published','failed','cancelled','uncertain','executing','verifying','succeeded','not_recovered'));
DROP INDEX IF EXISTS qdt_task_dispatch_budget;
CREATE INDEX qdt_task_dispatch_budget ON qdt_task_dispatch(agent_id,task_id,claimed_at)
 WHERE started_at IS NOT NULL OR state IN ('claimed','published','uncertain');
