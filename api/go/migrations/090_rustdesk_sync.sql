-- Abgleich mit dem eigenen RustDesk-API-Server: Zuordnung, Online-Status,
-- Client-Version und Alarm je Agent. Die Zuordnung selbst bleibt rustdesk_id.
ALTER TABLE qdt_rustdesk_device
 ADD COLUMN IF NOT EXISTS match_source varchar(16),
 ADD COLUMN IF NOT EXISTS online boolean,
 ADD COLUMN IF NOT EXISTS client_version varchar(64),
 ADD COLUMN IF NOT EXISTS latest_version varchar(64),
 ADD COLUMN IF NOT EXISTS last_seen timestamptz,
 ADD COLUMN IF NOT EXISTS last_session timestamptz,
 ADD COLUMN IF NOT EXISTS sync_state varchar(16),
 ADD COLUMN IF NOT EXISTS synced_at timestamptz,
 ADD COLUMN IF NOT EXISTS alert_id integer REFERENCES alerts_alert(id) ON DELETE SET NULL;
