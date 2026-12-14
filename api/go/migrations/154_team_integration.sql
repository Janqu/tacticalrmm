-- Connection to QDT Team (team.qdt.computer): tasks for tickets and automatic
-- time bookings. The token is sealed like other secrets (migration 151).

CREATE TABLE IF NOT EXISTS go_team_settings (
 id smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
 enabled boolean NOT NULL DEFAULT false,
 base_url text NOT NULL DEFAULT '',
 token text NOT NULL DEFAULT '',
 rmm_url text NOT NULL DEFAULT '',
 updated_at timestamptz,
 updated_by text NOT NULL DEFAULT ''
);
INSERT INTO go_team_settings(id) VALUES (1) ON CONFLICT DO NOTHING;

-- RMM client -> Team organisation (customerId of a booking).
CREATE TABLE IF NOT EXISTS go_team_customer (
 client_id integer PRIMARY KEY REFERENCES clients_client(id) ON DELETE CASCADE,
 organization_id bigint NOT NULL CHECK (organization_id > 0),
 organization_name text NOT NULL DEFAULT ''
);

-- One row per booked RMM time: a time entry or the minutes of a comment.
-- Triggers queue every change; the team-sync worker books it in Team
-- (idempotent by externalId) and records the outcome here.
CREATE TABLE IF NOT EXISTS go_team_booking (
 kind text NOT NULL CHECK (kind IN ('entry','comment')),
 ref_id bigint NOT NULL,
 record_id bigint NOT NULL,
 state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','synced','deleted','error','blocked')),
 team_booking_id bigint,
 attempts integer NOT NULL DEFAULT 0,
 next_at timestamptz NOT NULL DEFAULT now(),
 error text NOT NULL DEFAULT '',
 synced_at timestamptz,
 PRIMARY KEY (kind, ref_id)
);
CREATE INDEX IF NOT EXISTS go_team_booking_due ON go_team_booking(next_at) WHERE state IN ('pending','error');
CREATE INDEX IF NOT EXISTS go_team_booking_record ON go_team_booking(record_id);

CREATE OR REPLACE FUNCTION go_team_booking_queue() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
 k text := CASE WHEN TG_TABLE_NAME = 'go_service_time_entry' THEN 'entry' ELSE 'comment' END;
 ref bigint := COALESCE(NEW.id, OLD.id);
 rec bigint := COALESCE(NEW.record_id, OLD.record_id);
BEGIN
 IF NOT EXISTS (SELECT 1 FROM go_team_settings WHERE enabled) THEN
  RETURN NULL;
 END IF;
 -- Comments count only when they carry (or carried) minutes.
 IF k = 'comment' AND COALESCE((to_jsonb(NEW)->>'minutes')::int, 0) = 0 AND COALESCE((to_jsonb(OLD)->>'minutes')::int, 0) = 0 THEN
  RETURN NULL;
 END IF;
 INSERT INTO go_team_booking(kind, ref_id, record_id) VALUES (k, ref, rec)
 ON CONFLICT (kind, ref_id) DO UPDATE SET state = 'pending', attempts = 0, next_at = now(), error = '';
 RETURN NULL;
END $$;

DROP TRIGGER IF EXISTS go_team_booking_entry ON go_service_time_entry;
CREATE TRIGGER go_team_booking_entry AFTER INSERT OR UPDATE OR DELETE ON go_service_time_entry
 FOR EACH ROW EXECUTE FUNCTION go_team_booking_queue();
DROP TRIGGER IF EXISTS go_team_booking_comment ON go_service_comment;
CREATE TRIGGER go_team_booking_comment AFTER INSERT OR UPDATE OR DELETE ON go_service_comment
 FOR EACH ROW EXECUTE FUNCTION go_team_booking_queue();

DO $$
BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cetvwjar') THEN
  GRANT SELECT, INSERT, UPDATE, DELETE ON go_team_settings, go_team_customer, go_team_booking TO cetvwjar;
 END IF;
END $$;
