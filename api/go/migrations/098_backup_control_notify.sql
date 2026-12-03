-- Defaults for protection plans; client_id NULL holds for all clients.
CREATE TABLE IF NOT EXISTS qdt_backup_control_settings (
 client_id bigint REFERENCES clients_client(id) ON DELETE CASCADE,
 settings jsonb NOT NULL CHECK (jsonb_typeof(settings)='object'),
 version bigint NOT NULL DEFAULT 1,
 updated_by text NOT NULL DEFAULT '',
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS qdt_backup_control_settings_scope ON qdt_backup_control_settings(COALESCE(client_id,0));
-- Scripts around a backup. The controller never sees them; the RMM sends them to the
-- device itself. agent_id binds them: a profile moved to another device runs none.
CREATE TABLE IF NOT EXISTS qdt_backup_control_hook (
 site_id bigint NOT NULL REFERENCES clients_site(id) ON DELETE CASCADE,
 profile_id text NOT NULL,
 agent_id text NOT NULL,
 settings jsonb NOT NULL CHECK (jsonb_typeof(settings)='object'),
 updated_by text NOT NULL DEFAULT '',
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (site_id, profile_id)
);
CREATE INDEX IF NOT EXISTS qdt_backup_control_hook_agent ON qdt_backup_control_hook(site_id, agent_id);
CREATE TABLE IF NOT EXISTS qdt_backup_notify_rule (
 id bigserial PRIMARY KEY,
 enabled boolean NOT NULL DEFAULT true,
 scope text NOT NULL CHECK (scope IN ('global','client','site')),
 client_id bigint REFERENCES clients_client(id) ON DELETE CASCADE,
 site_id bigint REFERENCES clients_site(id) ON DELETE CASCADE,
 settings jsonb NOT NULL CHECK (jsonb_typeof(settings)='object'),
 version bigint NOT NULL DEFAULT 1,
 created_by text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 CHECK ((scope='client')=(client_id IS NOT NULL) AND (scope='site')=(site_id IS NOT NULL))
);
-- One row per problem from its first sight to its end. site_id NULL: no customer's data.
CREATE TABLE IF NOT EXISTS qdt_backup_notify_incident (
 id bigserial PRIMARY KEY,
 key text NOT NULL,
 event text NOT NULL,
 severity text NOT NULL CHECK (severity IN ('info','warning','critical')),
 site_id bigint REFERENCES clients_site(id) ON DELETE CASCADE,
 label text NOT NULL DEFAULT '',
 detail text NOT NULL DEFAULT '',
 since timestamptz NOT NULL,
 opened_at timestamptz NOT NULL,
 resolved_at timestamptz
);
CREATE UNIQUE INDEX IF NOT EXISTS qdt_backup_notify_incident_open ON qdt_backup_notify_incident(key) WHERE resolved_at IS NULL;
-- Outbox. A committed claim ends by its lease; transaction_id makes repetitions recognizable.
CREATE TABLE IF NOT EXISTS qdt_backup_notify_outbox (
 id bigserial PRIMARY KEY,
 rule_id bigint NOT NULL,
 scope text NOT NULL,
 client_id bigint,
 site_id bigint,
 kind text NOT NULL CHECK (kind IN ('open','reminder','resolved','digest','test')),
 recipient text NOT NULL,
 dedupe text UNIQUE,
 event text NOT NULL DEFAULT '',
 severity text NOT NULL DEFAULT 'info',
 client text NOT NULL DEFAULT '',
 site text NOT NULL DEFAULT '',
 host text NOT NULL DEFAULT '',
 subject text NOT NULL,
 body text NOT NULL,
 state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','sending','sent','failed','uncertain','canceled')),
 attempts integer NOT NULL DEFAULT 0,
 -- Attempts whose outcome is unknown; SMTP may have accepted the message.
 ambiguous integer NOT NULL DEFAULT 0,
 transaction_id uuid NOT NULL,
 lease_until timestamptz,
 next_attempt_at timestamptz NOT NULL DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now(),
 sent_at timestamptz,
 last_error text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS qdt_backup_notify_outbox_open ON qdt_backup_notify_outbox(recipient,id) WHERE state IN ('pending','sending');
-- Who was told about which incident. No row: not told, or the message certainly failed.
CREATE TABLE IF NOT EXISTS qdt_backup_notify_notice (
 incident_id bigint NOT NULL REFERENCES qdt_backup_notify_incident(id) ON DELETE CASCADE,
 recipient text NOT NULL,
 rule_id bigint NOT NULL,
 outbox_id bigint NOT NULL,
 sent_at timestamptz NOT NULL,
 resolved boolean NOT NULL DEFAULT false,
 PRIMARY KEY (incident_id, recipient)
);
CREATE INDEX IF NOT EXISTS qdt_backup_notify_notice_outbox ON qdt_backup_notify_notice(outbox_id);
