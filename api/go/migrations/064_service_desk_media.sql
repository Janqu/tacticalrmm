ALTER TABLE go_service_whatsapp_message ADD COLUMN IF NOT EXISTS media jsonb NOT NULL DEFAULT '[]';
ALTER TABLE go_service_whatsapp_message ADD COLUMN IF NOT EXISTS payload_hash text NOT NULL DEFAULT '';
ALTER TABLE go_service_whatsapp_message ADD COLUMN IF NOT EXISTS template_ref text NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS go_service_channel_file (
 id bigserial PRIMARY KEY,
 record_id bigint REFERENCES go_service_record(id),
 message_id bigint REFERENCES go_service_whatsapp_message(id),
 media_index integer NOT NULL DEFAULT 0 CHECK(media_index BETWEEN 0 AND 9),
 provider text NOT NULL CHECK(provider IN ('meta','telegram','twilio')),
 account text NOT NULL,
 actor text NOT NULL DEFAULT '',
 name text NOT NULL,
 mime text NOT NULL,
 data bytea NOT NULL CHECK(octet_length(data) BETWEEN 1 AND 10485760),
 token_hash text NOT NULL DEFAULT '',
 token_until timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(message_id,media_index)
);
CREATE INDEX IF NOT EXISTS go_service_channel_drafts ON go_service_channel_file(actor,created_at) WHERE message_id IS NULL;
