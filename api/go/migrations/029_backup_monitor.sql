CREATE TABLE IF NOT EXISTS qdt_backup_alert_context (
 alert_id bigint PRIMARY KEY REFERENCES alerts_alert(id) ON DELETE CASCADE,
 profile_id bigint REFERENCES qdt_backup_profile(id) ON DELETE SET NULL,
 agent_id bigint REFERENCES agents_agent(id) ON DELETE SET NULL,
 site_id bigint NOT NULL REFERENCES clients_site(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS qdt_backup_alert_profile ON qdt_backup_alert_context(profile_id);
