CREATE TABLE IF NOT EXISTS qdt_rustdesk_settings (
 id integer PRIMARY KEY CHECK (id = 1),
 config jsonb NOT NULL
);
CREATE TABLE IF NOT EXISTS qdt_rustdesk_device (
 agent_id varchar(255) PRIMARY KEY REFERENCES agents_agent(agent_id) ON DELETE CASCADE,
 rustdesk_id varchar(16),
 status jsonb NOT NULL,
 checked_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS qdt_rustdesk_device_id_unique
 ON qdt_rustdesk_device(rustdesk_id) WHERE rustdesk_id IS NOT NULL;
