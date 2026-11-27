CREATE TABLE IF NOT EXISTS go_siem_cursor (
 agent_id integer PRIMARY KEY REFERENCES agents_agent(id) ON DELETE CASCADE,
 site_id integer NOT NULL REFERENCES clients_site(id) ON DELETE CASCADE,
 stream_id text NOT NULL DEFAULT '',
 sequence bigint NOT NULL DEFAULT 0 CHECK(sequence >= 0),
 dropped_through bigint NOT NULL DEFAULT 0 CHECK(dropped_through >= 0),
 dropped_pending bigint NOT NULL DEFAULT 0 CHECK(dropped_pending >= 0),
 pending_watermark bigint NOT NULL DEFAULT 0 CHECK(pending_watermark >= 0),
 lost_events bigint NOT NULL DEFAULT 0 CHECK(lost_events >= 0),
 resets bigint NOT NULL DEFAULT 0 CHECK(resets >= 0),
 rebase_pending boolean NOT NULL DEFAULT false,
 checked_at timestamptz,
 next_poll_at timestamptz NOT NULL,
 poll_token uuid NOT NULL
);
CREATE INDEX IF NOT EXISTS go_siem_cursor_due ON go_siem_cursor(next_poll_at);

CREATE TABLE IF NOT EXISTS go_siem_alert (
 id bigserial PRIMARY KEY,
 agent_id integer NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
 site_id integer NOT NULL REFERENCES clients_site(id) ON DELETE CASCADE,
 stream_id text NOT NULL,
 sequence bigint NOT NULL CHECK(sequence > 0),
 time timestamptz NOT NULL,
 source text NOT NULL,
 kind text NOT NULL,
 vector text NOT NULL,
 severity text NOT NULL CHECK(severity IN ('low', 'medium', 'high')),
 stage text NOT NULL,
 direction text NOT NULL,
 source_ip text NOT NULL,
 source_port integer NOT NULL,
 destination_ip text NOT NULL,
 destination_port integer NOT NULL,
 protocol text NOT NULL,
 process text NOT NULL,
 detail text NOT NULL,
 event_id integer NOT NULL,
 UNIQUE(agent_id, stream_id, sequence)
);
CREATE INDEX IF NOT EXISTS go_siem_alert_site_recent ON go_siem_alert(site_id, id DESC);
CREATE INDEX IF NOT EXISTS go_siem_alert_agent_recent ON go_siem_alert(agent_id, id DESC);
