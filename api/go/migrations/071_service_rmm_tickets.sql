ALTER TABLE alerts_alerttemplate
 ADD COLUMN IF NOT EXISTS agent_create_ticket boolean NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS check_create_ticket boolean NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS task_create_ticket boolean NOT NULL DEFAULT false;
-- Keep the incident identity when old alerts or tickets are removed.
CREATE TABLE IF NOT EXISTS go_service_rmm_ticket (
 alert_id bigint PRIMARY KEY,
 record_id bigint REFERENCES go_service_record(id) ON DELETE SET NULL,
 recovered_at timestamptz
);
