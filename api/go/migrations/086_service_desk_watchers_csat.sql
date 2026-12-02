-- Ticket watchers: staff users (notified by mail) or contacts of the ticket's client (Cc on public replies).
CREATE TABLE IF NOT EXISTS go_service_watcher (
 id bigserial PRIMARY KEY,
 record_id bigint NOT NULL REFERENCES go_service_record(id) ON DELETE CASCADE,
 user_id integer REFERENCES accounts_user(id) ON DELETE CASCADE,
 contact_id bigint REFERENCES go_service_contact(id) ON DELETE CASCADE,
 created_at timestamptz NOT NULL DEFAULT now(),
 CHECK((user_id IS NULL) <> (contact_id IS NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS go_service_watcher_user ON go_service_watcher(record_id,user_id) WHERE user_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS go_service_watcher_contact ON go_service_watcher(record_id,contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS go_service_watcher_by_user ON go_service_watcher(user_id) WHERE user_id IS NOT NULL;

-- Pending staff notifications; the SLA worker mails and deletes them.
CREATE TABLE IF NOT EXISTS go_service_watch_event (
 id bigserial PRIMARY KEY,
 record_id bigint NOT NULL REFERENCES go_service_record(id) ON DELETE CASCADE,
 actor text NOT NULL,
 summary text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);

-- One satisfaction rating per ticket. Only the SHA-256 of the mailed token is stored.
CREATE TABLE IF NOT EXISTS go_service_csat_config (
 id boolean PRIMARY KEY DEFAULT true CHECK(id),
 enabled boolean NOT NULL DEFAULT false
);
INSERT INTO go_service_csat_config(id) VALUES(true) ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS go_service_csat (
 record_id bigint PRIMARY KEY REFERENCES go_service_record(id) ON DELETE CASCADE,
 token_hash text UNIQUE,
 expires_at timestamptz,
 rating smallint CHECK(rating BETWEEN 1 AND 5),
 comment text NOT NULL DEFAULT '' CHECK(length(comment) <= 2000),
 rated_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 CHECK((rating IS NULL) = (rated_at IS NULL))
);
-- Survey mails ride the customer outbound queue; the token is created at send time.
ALTER TABLE go_service_outbound ADD COLUMN IF NOT EXISTS survey boolean NOT NULL DEFAULT false;

-- Every close path (staff, flows, replies) queues the survey once; merged stubs never do.
CREATE OR REPLACE FUNCTION go_service_csat_close() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.kind = 'tickets' AND NEW.status = 'closed' AND OLD.status <> 'closed' AND NEW.merged_into_id IS NULL
  AND NEW.requester_id IS NOT NULL AND NEW.portal_visible AND (SELECT enabled FROM go_service_csat_config) THEN
  INSERT INTO go_service_csat(record_id) VALUES(NEW.id) ON CONFLICT DO NOTHING;
  IF FOUND THEN
   INSERT INTO go_service_outbound(record_id,recipient_id,body,survey) VALUES(NEW.id,NEW.requester_id,'',true);
  END IF;
 END IF;
 RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS go_service_csat_close ON go_service_record;
CREATE TRIGGER go_service_csat_close AFTER UPDATE OF status ON go_service_record
 FOR EACH ROW EXECUTE FUNCTION go_service_csat_close();
