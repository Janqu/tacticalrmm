-- The QDT Hilfe app also sends screen videos (WebM, 8 MiB), Windows event logs and problem
-- reports (UTF-8 text, 2 MiB) through the JSON upload route; the API validates content and size.
-- Only widens the kind list of migration 102, so every existing row stays valid.
-- Idempotent, and atomic even under plain psql autocommit: one statement drops and
-- re-adds the same named constraint.
DO $$
BEGIN
 ALTER TABLE go_service_portal_screenshot DROP CONSTRAINT IF EXISTS go_service_attachment_kind;
 ALTER TABLE go_service_portal_screenshot ADD CONSTRAINT go_service_attachment_kind
  CHECK (kind IN ('screenshot','file','diagnosis','video','eventlog','problems'));
END $$;
