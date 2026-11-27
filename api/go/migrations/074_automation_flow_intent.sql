ALTER TABLE go_automation_flow ADD COLUMN IF NOT EXISTS purpose text NOT NULL DEFAULT '';
ALTER TABLE go_automation_flow ADD COLUMN IF NOT EXISTS goal text NOT NULL DEFAULT '';
ALTER TABLE go_automation_flow_version ADD COLUMN IF NOT EXISTS purpose text NOT NULL DEFAULT '';
ALTER TABLE go_automation_flow_version ADD COLUMN IF NOT EXISTS goal text NOT NULL DEFAULT '';
