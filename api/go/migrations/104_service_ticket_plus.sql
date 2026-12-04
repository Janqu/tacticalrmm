-- Technician ticket view additions. Additive and idempotent; safe on a live database
-- (constant defaults, NOT VALID check, small indexes on go_service_record).
--
-- 1. Contact phone and internal technician note. Never part of portal or Hilfe-app responses.
ALTER TABLE go_service_contact
 ADD COLUMN IF NOT EXISTS phone varchar(40) NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS note text NOT NULL DEFAULT '';
DO $$
BEGIN
 ALTER TABLE go_service_contact ADD CONSTRAINT go_service_contact_note_length CHECK (char_length(note) <= 2000) NOT VALID;
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;
-- 2. Staff attachments from the technician composer. staff = uploaded by a technician;
-- internal = hidden from portal and Hilfe app; comment_id = the comment it was sent with.
-- A staff upload stays internal until it is sent with a public comment. Old binaries never
-- insert staff rows, so their defaults (portal upload, public) remain correct.
ALTER TABLE go_service_portal_screenshot
 ADD COLUMN IF NOT EXISTS staff boolean NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS internal boolean NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS comment_id bigint;
DO $$
BEGIN
 ALTER TABLE go_service_portal_screenshot ADD CONSTRAINT go_service_attachment_staff_internal CHECK (NOT staff OR internal OR comment_id IS NOT NULL) NOT VALID;
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;
-- 3. "Weitere Tickets": other tickets of the same requester or device, newest first.
CREATE INDEX IF NOT EXISTS go_service_record_requester ON go_service_record(requester_id, id DESC) WHERE kind='tickets' AND requester_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS go_service_record_agent ON go_service_record(agent_id, id DESC) WHERE kind='tickets' AND agent_id IS NOT NULL;
