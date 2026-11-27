ALTER TABLE qdt_agent_setup
 ADD COLUMN IF NOT EXISTS max_devices integer NOT NULL DEFAULT 1 CHECK (max_devices BETWEEN 1 AND 1000),
 ADD COLUMN IF NOT EXISTS used_devices integer NOT NULL DEFAULT 0 CHECK (used_devices BETWEEN 0 AND max_devices);

-- Preserve exhausted single-device grants when upgrading an existing installation.
UPDATE qdt_agent_setup SET used_devices=max_devices
 WHERE consumed_at IS NOT NULL AND used_devices<max_devices;
