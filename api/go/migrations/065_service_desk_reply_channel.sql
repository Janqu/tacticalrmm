ALTER TABLE go_service_comment ADD COLUMN IF NOT EXISTS source text NOT NULL DEFAULT 'staff';
CREATE TABLE IF NOT EXISTS go_service_channel_reply (
 id bigserial PRIMARY KEY,
 record_id bigint NOT NULL REFERENCES go_service_record(id),
 channel text NOT NULL CHECK(channel IN ('email','portal')),
 routing_key text NOT NULL,
 source_id bigint NOT NULL DEFAULT 0,
 target text NOT NULL DEFAULT '',
 mailbox text NOT NULL DEFAULT '',
 body text NOT NULL CHECK(length(body) BETWEEN 1 AND 10000),
 request_id text NOT NULL UNIQUE,
 actor text NOT NULL,
 state text NOT NULL CHECK(state IN ('pending','sending','sent','failed','cancelled')),
 created_at timestamptz NOT NULL DEFAULT now(),
 attempted_at timestamptz,
 completed_at timestamptz
);
CREATE INDEX IF NOT EXISTS go_service_channel_reply_pending ON go_service_channel_reply(id) WHERE state='pending';
