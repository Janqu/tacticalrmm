ALTER TABLE qdt_backup_restore
 ADD COLUMN IF NOT EXISTS operation text NOT NULL DEFAULT 'restore' CHECK(operation IN ('restore','verify')),
 ADD COLUMN IF NOT EXISTS source text NOT NULL DEFAULT 'primary' CHECK(source IN ('primary','replica'));
CREATE UNIQUE INDEX IF NOT EXISTS qdt_backup_verify_active ON qdt_backup_restore(run_id,agent_id,source)
 WHERE operation='verify' AND status IN ('queued','running');
