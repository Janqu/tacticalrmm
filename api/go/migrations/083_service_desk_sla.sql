-- SLA targets per priority; a client row overrides the global (client_id NULL) row.
CREATE TABLE IF NOT EXISTS go_service_sla_policy (
 id bigserial PRIMARY KEY,
 client_id integer REFERENCES clients_client(id) ON DELETE CASCADE,
 priority text NOT NULL CHECK(priority IN ('low','normal','high','urgent')),
 response_minutes integer CHECK(response_minutes BETWEEN 1 AND 525600),
 resolution_minutes integer CHECK(resolution_minutes BETWEEN 1 AND 525600),
 escalation_user_id integer REFERENCES accounts_user(id) ON DELETE SET NULL,
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS go_service_sla_policy_scope ON go_service_sla_policy(COALESCE(client_id,0),priority);
ALTER TABLE go_service_record
 ADD COLUMN IF NOT EXISTS first_response_at timestamptz,
 ADD COLUMN IF NOT EXISTS response_due_at timestamptz,
 ADD COLUMN IF NOT EXISTS resolution_due_at timestamptz,
 ADD COLUMN IF NOT EXISTS sla_paused_at timestamptz,
 ADD COLUMN IF NOT EXISTS sla_paused_seconds integer NOT NULL DEFAULT 0,
 ADD COLUMN IF NOT EXISTS sla_escalations text[] NOT NULL DEFAULT '{}';
CREATE INDEX IF NOT EXISTS go_service_record_sla ON go_service_record(resolution_due_at) WHERE kind='tickets' AND status<>'closed';

-- Every ticket path (staff, portal, mail, WhatsApp, RMM, flows) gets its deadlines
-- here. Status 'waiting' pauses the clock; leaving it shifts both deadlines.
CREATE OR REPLACE FUNCTION go_service_sla() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
 response integer;
 resolution integer;
BEGIN
 IF NEW.kind <> 'tickets' THEN
  RETURN NEW;
 END IF;
 IF TG_OP = 'UPDATE' THEN
  IF OLD.status <> 'waiting' AND NEW.status = 'waiting' THEN
   NEW.sla_paused_at := now();
  ELSIF OLD.status = 'waiting' AND NEW.status <> 'waiting' AND OLD.sla_paused_at IS NOT NULL THEN
   NEW.sla_paused_seconds := OLD.sla_paused_seconds + GREATEST(0, extract(epoch FROM now() - OLD.sla_paused_at))::integer;
   NEW.sla_paused_at := NULL;
  END IF;
  IF NEW.priority = OLD.priority AND NEW.sla_paused_seconds = OLD.sla_paused_seconds THEN
   RETURN NEW;
  END IF;
  IF NEW.priority <> OLD.priority THEN
   NEW.sla_escalations := '{}';
  END IF;
 END IF;
 SELECT p.response_minutes, p.resolution_minutes INTO response, resolution FROM go_service_sla_policy p
  WHERE p.priority = NEW.priority AND (p.client_id IS NULL OR p.client_id = (SELECT client_id FROM clients_site WHERE id = NEW.site_id))
  ORDER BY p.client_id NULLS LAST LIMIT 1;
 NEW.response_due_at := NEW.created_at + make_interval(mins => response, secs => NEW.sla_paused_seconds);
 NEW.resolution_due_at := NEW.created_at + make_interval(mins => resolution, secs => NEW.sla_paused_seconds);
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS go_service_sla ON go_service_record;
CREATE TRIGGER go_service_sla BEFORE INSERT OR UPDATE OF status, priority ON go_service_record
 FOR EACH ROW EXECUTE FUNCTION go_service_sla();

-- First staff answer the customer can see: public staff comment, mail/portal reply, outgoing messenger reply.
CREATE OR REPLACE FUNCTION go_service_first_response() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE go_service_record SET first_response_at = now() WHERE id = NEW.record_id AND kind = 'tickets' AND first_response_at IS NULL;
 RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS go_service_first_response ON go_service_comment;
CREATE TRIGGER go_service_first_response AFTER INSERT ON go_service_comment
 FOR EACH ROW WHEN (NEW.public AND NEW.source = 'staff') EXECUTE FUNCTION go_service_first_response();
DROP TRIGGER IF EXISTS go_service_first_response ON go_service_channel_reply;
CREATE TRIGGER go_service_first_response AFTER INSERT ON go_service_channel_reply
 FOR EACH ROW EXECUTE FUNCTION go_service_first_response();
DROP TRIGGER IF EXISTS go_service_first_response ON go_service_whatsapp_message;
CREATE TRIGGER go_service_first_response AFTER INSERT ON go_service_whatsapp_message
 FOR EACH ROW WHEN (NEW.direction = 'out' AND NEW.record_id IS NOT NULL) EXECUTE FUNCTION go_service_first_response();
