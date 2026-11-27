CREATE TABLE IF NOT EXISTS go_service_whatsapp_message (
 id bigserial PRIMARY KEY,
 provider_id text UNIQUE,
 phone_id text NOT NULL,
 sender text NOT NULL,
 body text NOT NULL CHECK(length(body)<=100000),
 direction text NOT NULL CHECK(direction IN ('in','out')),
 state text NOT NULL CHECK(state IN ('pending','imported','sending','sent','failed')),
 record_id bigint REFERENCES go_service_record(id),
 request_id text UNIQUE,
 actor text NOT NULL DEFAULT '',
 sent_at timestamptz NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 CHECK(direction<>'out' OR (record_id IS NOT NULL AND request_id IS NOT NULL)),
 CHECK(direction<>'in' OR provider_id IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS go_service_whatsapp_pending ON go_service_whatsapp_message(id) WHERE direction='in' AND state='pending';
CREATE INDEX IF NOT EXISTS go_service_whatsapp_thread ON go_service_whatsapp_message(record_id,id);
