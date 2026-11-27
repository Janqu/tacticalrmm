ALTER TABLE go_automation_flow_run ADD COLUMN IF NOT EXISTS pause_requested boolean NOT NULL DEFAULT false;
