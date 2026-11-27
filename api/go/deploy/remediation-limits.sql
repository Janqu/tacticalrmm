BEGIN;
ALTER TABLE autotasks_automatedtask
 ADD COLUMN IF NOT EXISTS remediation_max_24h integer NOT NULL DEFAULT 1 CHECK(remediation_max_24h BETWEEN 1 AND 100),
 ADD COLUMN IF NOT EXISTS remediation_cooldown_minutes integer NOT NULL DEFAULT 30 CHECK(remediation_cooldown_minutes BETWEEN 0 AND 1440),
 ADD COLUMN IF NOT EXISTS remediation_start_hour integer NOT NULL DEFAULT 0 CHECK(remediation_start_hour BETWEEN 0 AND 23),
 ADD COLUMN IF NOT EXISTS remediation_end_hour integer NOT NULL DEFAULT 24 CHECK(remediation_end_hour BETWEEN 1 AND 24);
CREATE INDEX IF NOT EXISTS qdt_task_dispatch_budget ON qdt_task_dispatch(agent_id,task_id,claimed_at) WHERE state IN ('claimed','published','uncertain');
COMMIT;
