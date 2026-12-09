-- Customer user administration: origin and login tracking per portal contact,
-- plus a per-client ticket visibility setting for the customer portal.
-- Existing contacts keep created_at/origin NULL (= unknown); only Microsoft
-- links are unambiguous enough to backfill.
ALTER TABLE go_service_contact ADD COLUMN IF NOT EXISTS created_at timestamptz;
ALTER TABLE go_service_contact ALTER COLUMN created_at SET DEFAULT now();
ALTER TABLE go_service_contact ADD COLUMN IF NOT EXISTS last_login_at timestamptz;
ALTER TABLE go_service_contact ADD COLUMN IF NOT EXISTS origin text CHECK(origin IN ('staff','registration','microsoft','invited'));
UPDATE go_service_contact p SET origin='microsoft' WHERE origin IS NULL AND EXISTS (SELECT 1 FROM go_service_portal_identity i WHERE i.contact_id=p.id);

-- A missing row means 'company', the behaviour before this migration.
-- 101_documentation_audience already created this table (articles_enabled); add
-- the column instead of a second CREATE, which IF NOT EXISTS would silently skip.
CREATE TABLE IF NOT EXISTS go_service_portal_client (
 client_id bigint PRIMARY KEY REFERENCES clients_client(id) ON DELETE CASCADE
);
ALTER TABLE go_service_portal_client ADD COLUMN IF NOT EXISTS ticket_visibility text NOT NULL DEFAULT 'company' CHECK(ticket_visibility IN ('company','site','own'));

-- Who locked a contact: customer admins may only lift their own locks.
ALTER TABLE go_service_contact ADD COLUMN IF NOT EXISTS locked_by text CHECK(locked_by IN ('staff','customer'));
UPDATE go_service_contact SET locked_by='staff' WHERE NOT enabled AND locked_by IS NULL;
