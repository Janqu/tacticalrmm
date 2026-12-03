-- Backup data no longer lives in this database; new plans use the backup controller.
-- Existing plans may finish moving: they can be paused and edited, not switched on again.
CREATE OR REPLACE FUNCTION qdt_backup_rmm_lock() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'Sicherungen auf dem RMM-Server sind gesperrt. Plan bitte über den Backup Controller einrichten.'
        USING ERRCODE = 'check_violation', CONSTRAINT = 'qdt_backup_rmm_lock';
END $$;
DROP TRIGGER IF EXISTS qdt_backup_profile_lock_insert ON qdt_backup_profile;
CREATE TRIGGER qdt_backup_profile_lock_insert BEFORE INSERT ON qdt_backup_profile
    FOR EACH ROW EXECUTE FUNCTION qdt_backup_rmm_lock();
DROP TRIGGER IF EXISTS qdt_backup_profile_lock_enable ON qdt_backup_profile;
CREATE TRIGGER qdt_backup_profile_lock_enable BEFORE UPDATE OF enabled ON qdt_backup_profile
    FOR EACH ROW WHEN (NEW.enabled AND NOT OLD.enabled) EXECUTE FUNCTION qdt_backup_rmm_lock();
