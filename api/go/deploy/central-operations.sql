BEGIN;
ALTER TABLE qdt_backup_restore
 ADD COLUMN IF NOT EXISTS cancel_requested_at timestamptz,
 ADD COLUMN IF NOT EXISTS request_hash text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS qdt_backup_restore_target_active ON qdt_backup_restore(agent_id) WHERE status IN ('queued','running');
COMMIT;
