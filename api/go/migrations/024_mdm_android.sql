CREATE TABLE IF NOT EXISTS qdt_mdm_android_connection (
    client_id integer PRIMARY KEY REFERENCES clients_client(id) ON DELETE RESTRICT,
    enterprise_name text NOT NULL UNIQUE,
    policy_name text NOT NULL,
    verified_at timestamptz NOT NULL,
    created_by varchar(255) NOT NULL
);

ALTER TABLE qdt_mdm_device DROP CONSTRAINT IF EXISTS qdt_mdm_device_state_check;
ALTER TABLE qdt_mdm_device ADD CONSTRAINT qdt_mdm_device_state_check CHECK (state IN ('planned','enrolling','managed'));
ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS android_enterprise text NOT NULL DEFAULT '';
ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS android_policy text NOT NULL DEFAULT '';
ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS enrollment_nonce text NOT NULL DEFAULT '';
ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS enrollment_name text NOT NULL DEFAULT '';
ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS enrollment_expires_at timestamptz;
ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS android_device_name text NOT NULL DEFAULT '';
ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS provider_state text NOT NULL DEFAULT '';
ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS applied_state text NOT NULL DEFAULT '';
ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS applied_policy text NOT NULL DEFAULT '';
ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS policy_compliant boolean;
ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS reported_serial text NOT NULL DEFAULT '';
ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS reported_model text NOT NULL DEFAULT '';
ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS os_version text NOT NULL DEFAULT '';
ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS last_seen timestamptz;
ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS synced_at timestamptz;
CREATE UNIQUE INDEX IF NOT EXISTS qdt_mdm_android_device_unique ON qdt_mdm_device(android_device_name) WHERE android_device_name <> '';
CREATE UNIQUE INDEX IF NOT EXISTS qdt_mdm_android_nonce_unique ON qdt_mdm_device(enrollment_nonce) WHERE enrollment_nonce <> '';

ALTER TABLE qdt_mdm_event DROP CONSTRAINT IF EXISTS qdt_mdm_event_action_check;
-- Include later revocation events so replaying the atomic upgrade bundle is safe.
ALTER TABLE qdt_mdm_event ADD CONSTRAINT qdt_mdm_event_action_check CHECK (action IN ('add','modify','delete','enroll','enroll_failed','sync','revoke_requested','token_revoked'));
