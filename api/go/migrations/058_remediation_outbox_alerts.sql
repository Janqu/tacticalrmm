-- Server observation time survives retries and API restarts; never trust agent clocks.
ALTER TABLE go_remediation_outbox_status
 ADD COLUMN IF NOT EXISTS first_seen_at timestamptz NOT NULL DEFAULT now(),
 ADD COLUMN IF NOT EXISTS warned_at timestamptz,
 ADD COLUMN IF NOT EXISTS alert_id bigint REFERENCES alerts_alert(id) ON DELETE SET NULL;
-- warned_at remains after manual resolution/deletion to prevent repeated warnings.
CREATE INDEX IF NOT EXISTS go_remediation_outbox_unwarned
 ON go_remediation_outbox_status(first_seen_at) WHERE warned_at IS NULL;
