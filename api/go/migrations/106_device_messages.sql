-- Technician messages shown by the QDT Hilfe app on one device (plain text, no markup).
-- site_id pins a message to the device's site at send time: after a reassignment the
-- device session no longer matches and old messages stay hidden. Additive and idempotent.
CREATE TABLE IF NOT EXISTS go_device_message (
 id bigserial PRIMARY KEY,
 agent_id bigint NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
 site_id bigint NOT NULL REFERENCES clients_site(id) ON DELETE CASCADE,
 created_by varchar(150) NOT NULL,
 title varchar(120) NOT NULL CHECK (btrim(title) <> ''),
 body text NOT NULL CHECK (char_length(body) BETWEEN 1 AND 4000),
 level varchar(16) NOT NULL DEFAULT 'info' CHECK (level IN ('info', 'wichtig')),
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz CHECK (expires_at IS NULL OR expires_at > created_at),
 read_at timestamptz,
 acked_at timestamptz,
 acked_by varchar(256)
);
CREATE INDEX IF NOT EXISTS go_device_message_agent ON go_device_message(agent_id, created_at DESC);
CREATE INDEX IF NOT EXISTS go_device_message_open ON go_device_message(agent_id) WHERE acked_at IS NULL;
