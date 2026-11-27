ALTER TABLE go_automation_flow_run ADD COLUMN IF NOT EXISTS debug_step boolean NOT NULL DEFAULT false;
ALTER TABLE go_automation_flow_run DROP CONSTRAINT IF EXISTS go_automation_flow_run_status_check;
ALTER TABLE go_automation_flow_run ADD CONSTRAINT go_automation_flow_run_status_check
 CHECK (status IN ('queued','running','waiting','paused','aborting','succeeded','failed','suspended','unknown','aborted'));
DROP INDEX IF EXISTS go_flow_one_active_run;
CREATE UNIQUE INDEX go_flow_one_active_run ON go_automation_flow_run(agent_id)
 WHERE status IN ('queued','running','waiting','paused','aborting');
