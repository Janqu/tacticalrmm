-- 'pending' runs wait behind the device's active run; they are not part of go_flow_one_active_run.
ALTER TABLE go_automation_flow_run DROP CONSTRAINT IF EXISTS go_automation_flow_run_status_check;
ALTER TABLE go_automation_flow_run ADD CONSTRAINT go_automation_flow_run_status_check
 CHECK (status IN ('pending','queued','running','waiting','paused','aborting','succeeded','failed','suspended','unknown','aborted'));
CREATE INDEX IF NOT EXISTS go_flow_run_pending ON go_automation_flow_run(agent_id,id) WHERE status='pending';
-- Technician steps no longer wait forever.
UPDATE go_automation_flow_run SET due_at=now()+interval '24 hours' WHERE due_at='infinity';
