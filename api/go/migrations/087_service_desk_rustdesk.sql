-- RustDesk-Sitzung aus einem Ticket: Der Klick legt einen offenen Eintrag an;
-- der sync-rustdesk-Job ordnet die beendete Sitzung zu (session_id = Audit-ID
-- beim RustDesk-Server, genau einmal) und bucht die Zeit. Offene Einträge
-- verfallen nach 24 Stunden.
CREATE TABLE IF NOT EXISTS go_service_rustdesk_session (
 id bigserial PRIMARY KEY,
 record_id bigint NOT NULL REFERENCES go_service_record(id) ON DELETE CASCADE,
 agent_id varchar(255) NOT NULL REFERENCES agents_agent(agent_id) ON DELETE CASCADE,
 rustdesk_id varchar(16) NOT NULL,
 user_id integer NOT NULL REFERENCES accounts_user(id) ON DELETE CASCADE,
 started_at timestamptz NOT NULL DEFAULT now(),
 session_id bigint UNIQUE,
 minutes integer,
 booked_at timestamptz
);
CREATE INDEX IF NOT EXISTS go_service_rustdesk_session_pending ON go_service_rustdesk_session(rustdesk_id,user_id) WHERE session_id IS NULL;
