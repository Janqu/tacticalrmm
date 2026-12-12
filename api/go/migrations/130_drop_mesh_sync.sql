-- MeshCentral is retired; its Go sync outbox has no reader or writer left.
-- Already dropped on production, so this must stay idempotent.
DROP TABLE IF EXISTS go_mesh_sync;

-- The legacy column stays for older binaries; new rows no longer name it.
ALTER TABLE core_coresettings ALTER COLUMN sync_mesh_with_trmm SET DEFAULT false;

-- Removal jobs no longer wait for MeshCentral. Finish rows parked there.
UPDATE go_agent_removal SET stage = 'done', updated_at = CURRENT_TIMESTAMP WHERE stage = 'mesh';
