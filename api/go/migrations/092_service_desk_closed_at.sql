-- When a ticket was last closed; reports measure resolution time from it.
-- Set on every path that changes status to closed (staff, portal, mail, flows, merge), cleared on reopen.
ALTER TABLE go_service_record ADD COLUMN IF NOT EXISTS closed_at timestamptz;
-- Approximate: tickets closed before 092 get their last change time (updated_at), which may be a later edit.
UPDATE go_service_record SET closed_at = updated_at WHERE kind = 'tickets' AND status = 'closed' AND closed_at IS NULL;

CREATE OR REPLACE FUNCTION go_service_closed_at() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.status <> 'closed' THEN
  NEW.closed_at := NULL;
 ELSIF TG_OP = 'INSERT' OR OLD.status <> 'closed' THEN
  NEW.closed_at := now();
 END IF;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS go_service_closed_at ON go_service_record;
CREATE TRIGGER go_service_closed_at BEFORE INSERT OR UPDATE OF status ON go_service_record
 FOR EACH ROW EXECUTE FUNCTION go_service_closed_at();

-- 083 shifts response_due_at on every later pause, which would turn a late answer into a met target.
-- The due date is final once answered; an answer during a pause gets that pause credited.
-- The name sorts after go_service_sla, so this runs last.
CREATE OR REPLACE FUNCTION go_service_sla_response_final() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF OLD.first_response_at IS NOT NULL THEN
  NEW.response_due_at := OLD.response_due_at;
 ELSIF NEW.first_response_at IS NOT NULL AND OLD.sla_paused_at IS NOT NULL THEN
  NEW.response_due_at := OLD.response_due_at + (now() - OLD.sla_paused_at);
 END IF;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS go_service_sla_response_final ON go_service_record;
CREATE TRIGGER go_service_sla_response_final BEFORE UPDATE OF status, priority, first_response_at ON go_service_record
 FOR EACH ROW WHEN (OLD.kind = 'tickets') EXECUTE FUNCTION go_service_sla_response_final();
