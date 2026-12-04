-- Own role right for technician messages to a device (QDT Hilfe), replacing the
-- can_run_scripts check. Default false; superusers and superuser roles have it implicitly.
-- Additive and idempotent. Run as table owner (postgres in production).
ALTER TABLE accounts_role ADD COLUMN IF NOT EXISTS can_send_device_messages boolean NOT NULL DEFAULT false;

-- Production: accounts_role belongs to postgres, the API runs as cetvwjar. Table-level
-- privileges already cover a new column, column-level ones do not, so grant the column
-- explicitly (harmless next to table-level privileges). Role create and edit need all three.
DO $$
BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='cetvwjar') THEN
  GRANT SELECT (can_send_device_messages), INSERT (can_send_device_messages), UPDATE (can_send_device_messages) ON accounts_role TO cetvwjar;
 END IF;
END $$;
