-- Ticket collaboration: @mentions in comments, who has a ticket open or is
-- replying, and the sensor behind a sensor-alert ticket.

-- One row per mentioned technician and comment. The mail job sets mailed_at;
-- opening the ticket (or "gelesen") sets seen_at.
CREATE TABLE IF NOT EXISTS go_service_mention (
 id bigserial PRIMARY KEY,
 record_id bigint NOT NULL REFERENCES go_service_record(id) ON DELETE CASCADE,
 comment_id bigint NOT NULL REFERENCES go_service_comment(id) ON DELETE CASCADE,
 user_id integer NOT NULL REFERENCES accounts_user(id) ON DELETE CASCADE,
 actor text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 seen_at timestamptz,
 mailed_at timestamptz,
 UNIQUE (comment_id, user_id)
);
CREATE INDEX IF NOT EXISTS go_service_mention_unseen ON go_service_mention(user_id, id) WHERE seen_at IS NULL;
CREATE INDEX IF NOT EXISTS go_service_mention_unmailed ON go_service_mention(id) WHERE mailed_at IS NULL;

-- Heartbeats of open ticket views (every 15 s); rows older than a minute
-- count as gone. Unlogged: losing them on a crash only hides presence briefly.
CREATE UNLOGGED TABLE IF NOT EXISTS go_service_presence (
 record_id bigint NOT NULL REFERENCES go_service_record(id) ON DELETE CASCADE,
 user_id integer NOT NULL REFERENCES accounts_user(id) ON DELETE CASCADE,
 mode text NOT NULL CHECK (mode IN ('viewing','typing')),
 seen_at timestamptz NOT NULL,
 PRIMARY KEY (record_id, user_id)
);

-- Sensor key of a sensor-alert ticket. The alert link on qdt_sensor_latest is
-- cleared on recovery, so the ticket keeps its own copy.
ALTER TABLE go_service_rmm_ticket ADD COLUMN IF NOT EXISTS sensor text;
ALTER TABLE go_service_rmm_ticket ADD COLUMN IF NOT EXISTS subject text;
ALTER TABLE go_service_rmm_ticket ADD COLUMN IF NOT EXISTS metric text;

DO $$
BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cetvwjar') THEN
  GRANT SELECT, INSERT, UPDATE, DELETE ON go_service_mention, go_service_presence TO cetvwjar;
  GRANT USAGE, SELECT ON SEQUENCE go_service_mention_id_seq TO cetvwjar;
 END IF;
END $$;
