BEGIN;
-- Backfill once; re-running must not regrant a revoked permission.
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='accounts_role' AND column_name='can_restore_backups') THEN
  ALTER TABLE accounts_role ADD COLUMN can_restore_backups boolean NOT NULL DEFAULT false;
  UPDATE accounts_role SET can_restore_backups=can_manage_sites;
 END IF;
END $$;
COMMIT;
