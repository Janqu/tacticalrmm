-- Existing notes stay internal; publishing requires an explicit staff action.
ALTER TABLE go_service_comment ADD COLUMN IF NOT EXISTS public boolean NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS go_service_contact (
 id bigserial PRIMARY KEY,
 email text NOT NULL UNIQUE CHECK(email=lower(email) AND length(email) BETWEEN 3 AND 254),
 name varchar(200) NOT NULL DEFAULT '',
 site_id bigint NOT NULL REFERENCES clients_site(id) ON DELETE RESTRICT,
 client_id bigint NOT NULL REFERENCES clients_client(id) ON DELETE RESTRICT,
 enabled boolean NOT NULL DEFAULT true,
 login_sent_at timestamptz
);
ALTER TABLE go_service_record ADD COLUMN IF NOT EXISTS portal_visible boolean NOT NULL DEFAULT false;
ALTER TABLE go_service_record ADD COLUMN IF NOT EXISTS requester_id bigint REFERENCES go_service_contact(id) ON DELETE RESTRICT;
ALTER TABLE go_service_record ADD COLUMN IF NOT EXISTS portal_client_id bigint REFERENCES clients_client(id) ON DELETE RESTRICT;
CREATE INDEX IF NOT EXISTS go_service_record_portal ON go_service_record(site_id,id DESC) WHERE portal_visible AND kind='tickets';

CREATE TABLE IF NOT EXISTS go_service_portal_token (
 digest text PRIMARY KEY,
 contact_id bigint NOT NULL REFERENCES go_service_contact(id) ON DELETE CASCADE,
 purpose text NOT NULL CHECK(purpose IN ('login','session')),
 expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS go_service_portal_token_expiry ON go_service_portal_token(expires_at);

CREATE TABLE IF NOT EXISTS go_service_mailbox (
 mailbox text PRIMARY KEY,
 started_at timestamptz NOT NULL DEFAULT now(),
 cursor text NOT NULL DEFAULT '',
 last_success_at timestamptz
);
CREATE TABLE IF NOT EXISTS go_service_inbound (
 id bigserial PRIMARY KEY,
 mailbox text NOT NULL REFERENCES go_service_mailbox(mailbox) ON DELETE RESTRICT,
 message_id text NOT NULL,
 conversation_id text NOT NULL DEFAULT '',
 sender text NOT NULL,
 subject text NOT NULL,
 body text NOT NULL,
 has_attachments boolean NOT NULL DEFAULT false,
 received_at timestamptz NOT NULL,
 record_id bigint REFERENCES go_service_record(id) ON DELETE RESTRICT,
 state text NOT NULL CHECK(state IN ('pending','imported','ignored')),
 import_error text NOT NULL DEFAULT '',
 UNIQUE(mailbox,message_id)
);
CREATE INDEX IF NOT EXISTS go_service_inbound_pending ON go_service_inbound(id) WHERE state='pending';
CREATE TABLE IF NOT EXISTS go_service_outbound (
 id bigserial PRIMARY KEY,
 record_id bigint NOT NULL REFERENCES go_service_record(id) ON DELETE RESTRICT,
 recipient_id bigint NOT NULL REFERENCES go_service_contact(id) ON DELETE RESTRICT,
 body text NOT NULL,
 state text NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','sending','sent','failed','cancelled')),
 created_at timestamptz NOT NULL DEFAULT now(),
 attempted_at timestamptz,
 completed_at timestamptz
);
